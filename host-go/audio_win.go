package main

import (
	"fmt"
	"io"
	"os/exec"
	"runtime"
	"syscall"
	"time"
	"unsafe"

	"github.com/go-ole/go-ole"
	"github.com/moutend/go-wca/pkg/wca"
	"github.com/pion/webrtc/v4"
	"github.com/pion/webrtc/v4/pkg/media"
	"github.com/pion/webrtc/v4/pkg/media/oggreader"
)

// detectAudioAvailable checks whether a default Windows render endpoint exists for WASAPI loopback.
func detectAudioAvailable() bool {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err != nil {
		// S_FALSE (1) or RPC_E_CHANGED_MODE means COM already initialized on this thread.
		_ = err
	} else {
		defer ole.CoUninitialize()
	}

	var mmde *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &mmde); err != nil {
		return false
	}
	defer mmde.Release()

	var mmd *wca.IMMDevice
	if err := mmde.GetDefaultAudioEndpoint(wca.ERender, wca.EConsole, &mmd); err != nil {
		return false
	}
	defer mmd.Release()
	return true
}

// streamWASAPIAudio captures live Windows system audio via WASAPI loopback (pure Go, zero virtual cable),
// encodes it to low-latency 64kbps Opus via ffmpeg libopus, and streams Ogg Opus pages over WebRTC.
func (m *WebRTCManager) streamWASAPIAudio(s *rtcSession) {
	if s.audioTrack == nil {
		return
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()

	if err := ole.CoInitializeEx(0, ole.COINIT_MULTITHREADED); err == nil {
		defer ole.CoUninitialize()
	}

	var mmde *wca.IMMDeviceEnumerator
	if err := wca.CoCreateInstance(wca.CLSID_MMDeviceEnumerator, 0, wca.CLSCTX_ALL, wca.IID_IMMDeviceEnumerator, &mmde); err != nil {
		m.onLog("audio", fmt.Sprintf("WASAPI init skipped: %v", err))
		return
	}
	defer mmde.Release()

	var mmd *wca.IMMDevice
	if err := mmde.GetDefaultAudioEndpoint(wca.ERender, wca.EConsole, &mmd); err != nil {
		m.onLog("audio", fmt.Sprintf("No default audio output: %v", err))
		return
	}
	defer mmd.Release()

	var ac *wca.IAudioClient
	if err := mmd.Activate(wca.IID_IAudioClient, wca.CLSCTX_ALL, nil, &ac); err != nil {
		m.onLog("audio", fmt.Sprintf("AudioClient activate failed: %v", err))
		return
	}
	defer ac.Release()

	var wfx *wca.WAVEFORMATEX
	if err := ac.GetMixFormat(&wfx); err != nil {
		m.onLog("audio", fmt.Sprintf("GetMixFormat failed: %v", err))
		return
	}
	defer ole.CoTaskMemFree(uintptr(unsafe.Pointer(wfx)))

	sampleRate := int(wfx.NSamplesPerSec)
	channels := int(wfx.NChannels)
	bits := int(wfx.WBitsPerSample)
	blockAlign := int(wfx.NBlockAlign)
	if sampleRate <= 0 || channels <= 0 || blockAlign <= 0 {
		m.onLog("audio", "Unsupported audio mix format")
		return
	}

	// Detect PCM float32 vs int16 (Windows mix format is almost always 32-bit float IEEE: tag=3 or extensible 0xFFFE).
	inFmt := "f32le"
	if bits == 16 {
		inFmt = "s16le"
	}

	var defaultPeriod wca.REFERENCE_TIME
	var minPeriod wca.REFERENCE_TIME
	_ = ac.GetDevicePeriod(&defaultPeriod, &minPeriod)
	const bufDuration = 200 * 10000 // 200ms buffer in 100ns units
	if err := ac.Initialize(wca.AUDCLNT_SHAREMODE_SHARED, wca.AUDCLNT_STREAMFLAGS_LOOPBACK, bufDuration, 0, wfx, nil); err != nil {
		m.onLog("audio", fmt.Sprintf("WASAPI loopback init failed: %v", err))
		return
	}

	var acc *wca.IAudioCaptureClient
	if err := ac.GetService(wca.IID_IAudioCaptureClient, &acc); err != nil {
		m.onLog("audio", fmt.Sprintf("AudioCaptureClient failed: %v", err))
		return
	}
	defer acc.Release()

	if err := ac.Start(); err != nil {
		m.onLog("audio", fmt.Sprintf("WASAPI start failed: %v", err))
		return
	}
	defer ac.Stop()

	// Spawn low-latency ffmpeg libopus encoder (stdin raw PCM -> stdout Ogg Opus pages).
	cmd := exec.Command(resolveFFmpegPath(),
		"-hide_banner", "-loglevel", "error",
		"-f", inFmt, "-ar", fmt.Sprintf("%d", sampleRate), "-ac", fmt.Sprintf("%d", channels),
		"-i", "pipe:0",
		"-c:a", "libopus", "-b:a", "64k", "-vbr", "on", "-application", "lowdelay",
		"-frame_duration", "20", "-page_duration", "20000",
		"-ar", "48000", "-ac", "2",
		"-f", "ogg", "pipe:1",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true}
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return
	}
	if err := cmd.Start(); err != nil {
		m.onLog("audio", fmt.Sprintf("Opus encoder start failed: %v", err))
		return
	}
	s.audioMu.Lock()
	s.audioCmd = cmd
	s.audioMu.Unlock()
	defer func() {
		_ = stdin.Close()
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		_ = cmd.Wait()
	}()

	m.onLog("audio", fmt.Sprintf("Live WASAPI→Opus active (%dHz/%dch %s → 64kbps Opus)", sampleRate, channels, inFmt))

	// Reader goroutine: Ogg Opus pages -> WebRTC audio track.
	go func() {
		ogg, _, err := oggreader.NewWith(stdout)
		if err != nil {
			return
		}
		var lastGranule uint64
		for {
			select {
			case <-s.stopCh:
				return
			default:
			}
			pageData, pageHeader, err := ogg.ParseNextPage()
			if err != nil {
				if err != io.EOF {
					// Silence normal shutdown noise
				}
				return
			}
			if len(pageData) == 0 {
				continue
			}
			// Skip OpusTags header page if encountered.
			if len(pageData) >= 8 && string(pageData[:8]) == "OpusTags" {
				continue
			}
			var sampleCount uint64
			if pageHeader.GranulePosition > lastGranule {
				sampleCount = pageHeader.GranulePosition - lastGranule
			}
			lastGranule = pageHeader.GranulePosition
			dur := 20 * time.Millisecond
			if sampleCount > 0 {
				dur = time.Duration(sampleCount) * time.Second / 48000
				if dur <= 0 || dur > 200*time.Millisecond {
					dur = 20 * time.Millisecond
				}
			}
			_ = s.audioTrack.WriteSample(media.Sample{Data: pageData, Duration: dur})
		}
	}()

	// Capture loop: emit steady silence frames when Windows isn't playing sound so Opus stays live & synced.
	silenceChunkFrames := sampleRate / 50 // 20ms
	silenceBuf := make([]byte, silenceChunkFrames*blockAlign)
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()

	lastDataAt := time.Now()
	for {
		select {
		case <-s.stopCh:
			return
		case <-ticker.C:
			wroteAny := false
			for {
				var packetLen uint32
				if err := acc.GetNextPacketSize(&packetLen); err != nil {
					return
				}
				if packetLen == 0 {
					break
				}
				var dataPtr *byte
				var framesToRead uint32
				var flags uint32
				var devPos, qpcPos uint64
				if err := acc.GetBuffer(&dataPtr, &framesToRead, &flags, &devPos, &qpcPos); err != nil {
					return
				}
				nbytes := int(framesToRead) * blockAlign
				if nbytes > 0 {
					if flags&wca.AUDCLNT_BUFFERFLAGS_SILENT != 0 {
						if len(silenceBuf) < nbytes {
							silenceBuf = make([]byte, nbytes)
						}
						_, _ = stdin.Write(silenceBuf[:nbytes])
					} else if dataPtr != nil {
						chunk := unsafe.Slice(dataPtr, nbytes)
						if _, err := stdin.Write(chunk); err != nil {
							_ = acc.ReleaseBuffer(framesToRead)
							return
						}
					}
					wroteAny = true
					lastDataAt = time.Now()
				}
				_ = acc.ReleaseBuffer(framesToRead)
			}
			if !wroteAny && time.Since(lastDataAt) >= 25*time.Millisecond {
				if _, err := stdin.Write(silenceBuf); err != nil {
					return
				}
				lastDataAt = time.Now()
			}
		}
	}
}

func makeOpusAudioTrack() (*webrtc.TrackLocalStaticSample, error) {
	return webrtc.NewTrackLocalStaticSample(
		webrtc.RTPCodecCapability{MimeType: webrtc.MimeTypeOpus, ClockRate: 48000, Channels: 2},
		"audio",
		"myconnect-pc-audio",
	)
}
