package com.myconnect.app;

import android.app.Activity;
import android.app.Notification;
import android.app.NotificationChannel;
import android.app.NotificationManager;
import android.app.PendingIntent;
import android.app.Service;
import android.content.Intent;
import android.content.SharedPreferences;
import android.content.pm.ServiceInfo;
import android.hardware.display.DisplayManager;
import android.hardware.display.VirtualDisplay;
import android.media.MediaCodec;
import android.media.MediaCodecInfo;
import android.media.MediaFormat;
import android.media.projection.MediaProjection;
import android.media.projection.MediaProjectionManager;
import android.os.Build;
import android.os.IBinder;
import android.util.DisplayMetrics;
import android.view.Surface;

import org.json.JSONObject;

import java.nio.ByteBuffer;
import java.util.concurrent.TimeUnit;

import okhttp3.OkHttpClient;
import okhttp3.Request;
import okhttp3.Response;
import okhttp3.WebSocket;
import okhttp3.WebSocketListener;
import okio.ByteString;

/**
 * Foreground service capturing the Android screen via MediaProjection +
 * hardware MediaCodec H.264 encoder, streaming to the paired PC and executing
 * encrypted PHONE_TAP / PHONE_SWIPE / PHONE_ACTION control commands.
 */
public class PhoneShareService extends Service {
    public static final String ACTION_START = "com.myconnect.app.SHARE_START";
    public static final String ACTION_STOP = "com.myconnect.app.SHARE_STOP";
    public static final String EXTRA_RESULT_CODE = "result_code";
    public static final String EXTRA_DATA = "data_intent";
    private static final String CHANNEL_ID = "myconnect_share";
    private static final int NOTIF_ID = 2001;

    public static volatile boolean isRunning = false;

    private final OkHttpClient http = new OkHttpClient.Builder()
            .connectTimeout(5, TimeUnit.SECONDS)
            .readTimeout(0, TimeUnit.SECONDS)
            .build();

    private MediaProjection projection;
    private VirtualDisplay virtualDisplay;
    private MediaCodec encoder;
    private Surface inputSurface;
    private WebSocket videoWs;
    private WebSocket ctrlWs;
    private Thread encoderThread;
    private volatile boolean running = false;

    private byte[] aesKey;
    private byte[] cachedConfigPrefix;

    @Override
    public IBinder onBind(Intent intent) {
        return null;
    }

    @Override
    public int onStartCommand(Intent intent, int flags, int startId) {
        if (intent == null || ACTION_STOP.equals(intent.getAction())) {
            stopSharing();
            stopSelf();
            return START_NOT_STICKY;
        }
        if (ACTION_START.equals(intent.getAction())) {
            int resultCode = intent.getIntExtra(EXTRA_RESULT_CODE, Activity.RESULT_CANCELED);
            Intent data = intent.getParcelableExtra(EXTRA_DATA);
            if (resultCode != Activity.RESULT_OK || data == null) {
                stopSelf();
                return START_NOT_STICKY;
            }
            startForegroundNotif();
            startSharing(resultCode, data);
        }
        return START_NOT_STICKY;
    }

    private void startForegroundNotif() {
        NotificationManager nm = (NotificationManager) getSystemService(NOTIFICATION_SERVICE);
        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.O) {
            NotificationChannel ch = new NotificationChannel(
                    CHANNEL_ID, "MyConnect Screen Share", NotificationManager.IMPORTANCE_LOW);
            nm.createNotificationChannel(ch);
        }
        Intent stopIntent = new Intent(this, PhoneShareService.class).setAction(ACTION_STOP);
        PendingIntent stopPi = PendingIntent.getService(
                this, 1, stopIntent,
                Build.VERSION.SDK_INT >= Build.VERSION_CODES.M
                        ? PendingIntent.FLAG_IMMUTABLE | PendingIntent.FLAG_UPDATE_CURRENT
                        : PendingIntent.FLAG_UPDATE_CURRENT);

        Notification.Builder b = Build.VERSION.SDK_INT >= Build.VERSION_CODES.O
                ? new Notification.Builder(this, CHANNEL_ID)
                : new Notification.Builder(this);
        Notification n = b.setContentTitle("MyConnect is sharing your screen")
                .setContentText("Tap Stop to end mirroring to your PC.")
                .setSmallIcon(android.R.drawable.stat_sys_upload)
                .addAction(android.R.drawable.ic_media_pause, "Stop", stopPi)
                .setOngoing(true)
                .build();

        if (Build.VERSION.SDK_INT >= Build.VERSION_CODES.Q) {
            startForeground(NOTIF_ID, n, ServiceInfo.FOREGROUND_SERVICE_TYPE_MEDIA_PROJECTION);
        } else {
            startForeground(NOTIF_ID, n);
        }
    }

    private void startSharing(int resultCode, Intent data) {
        if (running) stopSharing();
        running = true;
        isRunning = true;

        SharedPreferences sp = getSharedPreferences(CryptoProtocol.PREFS, MODE_PRIVATE);
        String lanHost = sp.getString("pc_host", null);
        String remoteHost = sp.getString("pc_remote_host", "");
        int pcPort = sp.getInt("pc_port", 8765);
        String token = sp.getString("pc_token", null);
        String keyB64 = sp.getString("pc_aes_key", null);
        String deviceId = CryptoProtocol.loadOrCreateIdentity(this).deviceId;
        if ((lanHost == null || lanHost.isEmpty()) && (remoteHost == null || remoteHost.isEmpty())) {
            stopSharing();
            stopSelf();
            return;
        }
        if (token == null || keyB64 == null) {
            stopSharing();
            stopSelf();
            return;
        }
        String pcHost = resolveReachableHost(lanHost, remoteHost, pcPort);
        aesKey = CryptoProtocol.b64d(keyB64);

        // Compute gentle even resolution for Realme C11 (2021) ~ 540x1200
        DisplayMetrics dm = getResources().getDisplayMetrics();
        int encW = 540;
        int encH = Math.round((float) dm.heightPixels * encW / Math.max(1, dm.widthPixels));
        encH = (encH / 2) * 2;
        if (encH < 640) encH = 960;
        int fps = 20;
        int bitrate = 1_500_000;

        String vUrl = "ws://" + pcHost + ":" + pcPort + "/ws/phone-screen-in?device_id=" + deviceId + "&token=" + token;
        String cUrl = "ws://" + pcHost + ":" + pcPort + "/ws/device?device_id=" + deviceId + "&token=" + token;

        final int fW = encW;
        final int fH = encH;
        videoWs = http.newWebSocket(new Request.Builder().url(vUrl).build(), new WebSocketListener() {
            @Override
            public void onOpen(WebSocket ws, Response r) {
                try {
                    JSONObject cfg = new JSONObject()
                            .put("type", "PHONE_VIDEO_CONFIG")
                            .put("codec", "h264")
                            .put("width", fW)
                            .put("height", fH)
                            .put("fps", fps);
                    ws.send(cfg.toString());
                } catch (Exception ignored) {
                }
            }

            @Override
            public void onFailure(WebSocket ws, Throwable t, Response r) {
                stopSharing();
                stopSelf();
            }
        });

        ctrlWs = http.newWebSocket(new Request.Builder().url(cUrl).build(), new WebSocketListener() {
            @Override
            public void onMessage(WebSocket ws, String text) {
                handleIncomingControl(ws, text);
            }
        });

        try {
            MediaProjectionManager mpm = (MediaProjectionManager) getSystemService(MEDIA_PROJECTION_SERVICE);
            projection = mpm.getMediaProjection(resultCode, data);
            if (projection == null) {
                stopSharing();
                stopSelf();
                return;
            }
            projection.registerCallback(new MediaProjection.Callback() {
                @Override
                public void onStop() {
                    stopSharing();
                    stopSelf();
                }
            }, null);

            MediaFormat fmt = MediaFormat.createVideoFormat("video/avc", encW, encH);
            fmt.setInteger(MediaFormat.KEY_COLOR_FORMAT, MediaCodecInfo.CodecCapabilities.COLOR_FormatSurface);
            fmt.setInteger(MediaFormat.KEY_BIT_RATE, bitrate);
            fmt.setInteger(MediaFormat.KEY_FRAME_RATE, fps);
            fmt.setInteger(MediaFormat.KEY_I_FRAME_INTERVAL, 1);

            encoder = MediaCodec.createEncoderByType("video/avc");
            encoder.configure(fmt, null, null, MediaCodec.CONFIGURE_FLAG_ENCODE);
            inputSurface = encoder.createInputSurface();
            encoder.start();

            virtualDisplay = projection.createVirtualDisplay(
                    "MyConnectMirror",
                    encW, encH, dm.densityDpi,
                    DisplayManager.VIRTUAL_DISPLAY_FLAG_AUTO_MIRROR,
                    inputSurface, null, null);

            encoderThread = new Thread(this::drainEncoderLoop, "mc-phone-enc");
            encoderThread.start();
        } catch (Exception e) {
            stopSharing();
            stopSelf();
        }
    }

    private void drainEncoderLoop() {
        MediaCodec.BufferInfo info = new MediaCodec.BufferInfo();
        while (running && encoder != null) {
            int outIdx;
            try {
                outIdx = encoder.dequeueOutputBuffer(info, 15_000);
            } catch (Exception e) {
                break;
            }
            if (outIdx < 0) continue;
            try {
                ByteBuffer buf = encoder.getOutputBuffer(outIdx);
                if (buf != null && info.size > 0) {
                    byte[] data = new byte[info.size];
                    buf.position(info.offset);
                    buf.limit(info.offset + info.size);
                    buf.get(data);
                    if ((info.flags & MediaCodec.BUFFER_FLAG_CODEC_CONFIG) != 0) {
                        cachedConfigPrefix = data;
                        sendVideoBytes(data);
                    } else {
                        if ((info.flags & MediaCodec.BUFFER_FLAG_KEY_FRAME) != 0 && cachedConfigPrefix != null) {
                            byte[] combined = new byte[cachedConfigPrefix.length + data.length];
                            System.arraycopy(cachedConfigPrefix, 0, combined, 0, cachedConfigPrefix.length);
                            System.arraycopy(data, 0, combined, cachedConfigPrefix.length, data.length);
                            sendVideoBytes(combined);
                        } else {
                            sendVideoBytes(data);
                        }
                    }
                }
            } finally {
                try {
                    encoder.releaseOutputBuffer(outIdx, false);
                } catch (Exception ignored) {
                }
            }
        }
    }

    private void sendVideoBytes(byte[] bytes) {
        WebSocket ws = videoWs;
        if (ws != null) {
            // Simple backpressure guard: drop non-critical if queue grows too large
            if (ws.queueSize() < 1_048_576L) {
                ws.send(ByteString.of(bytes));
            }
        }
    }

    private void handleIncomingControl(WebSocket ws, String text) {
        try {
            JSONObject msg = CryptoProtocol.decryptJson(aesKey, new JSONObject(text));
            String type = msg.optString("type", "").toUpperCase();
            if ("HELLO".equals(type) || "PONG".equals(type) || "TEXT_ACK".equals(type)) return;

            PhoneControlService acc = PhoneControlService.get();
            if (acc == null) {
                JSONObject ack = new JSONObject()
                        .put("type", "PHONE_CONTROL_ACK")
                        .put("detail", "Accessibility disabled on phone");
                ws.send(CryptoProtocol.encryptJson(aesKey, ack).toString());
                return;
            }
            if ("PHONE_TAP".equals(type)) {
                acc.tap((float) msg.optDouble("x", 0.5), (float) msg.optDouble("y", 0.5));
            } else if ("PHONE_SWIPE".equals(type)) {
                acc.swipe(
                        (float) msg.optDouble("x", 0.5),
                        (float) msg.optDouble("y", 0.5),
                        (float) msg.optDouble("x2", 0.5),
                        (float) msg.optDouble("y2", 0.5),
                        msg.optInt("durationMs", 250));
            } else if ("PHONE_ACTION".equals(type)) {
                acc.doGlobal(msg.optString("action", ""));
            }
        } catch (Exception ignored) {
        }
    }

    private void stopSharing() {
        running = false;
        isRunning = false;
        if (videoWs != null) {
            try { videoWs.close(1000, "stop"); } catch (Exception ignored) {}
            videoWs = null;
        }
        if (ctrlWs != null) {
            try { ctrlWs.close(1000, "stop"); } catch (Exception ignored) {}
            ctrlWs = null;
        }
        if (virtualDisplay != null) {
            try { virtualDisplay.release(); } catch (Exception ignored) {}
            virtualDisplay = null;
        }
        if (encoder != null) {
            try { encoder.stop(); } catch (Exception ignored) {}
            try { encoder.release(); } catch (Exception ignored) {}
            encoder = null;
        }
        if (inputSurface != null) {
            try { inputSurface.release(); } catch (Exception ignored) {}
            inputSurface = null;
        }
        if (projection != null) {
            try { projection.stop(); } catch (Exception ignored) {}
            projection = null;
        }
    }

    private String resolveReachableHost(String lan, String remote, int port) {
        if (lan != null && !lan.isEmpty() && canTcp(lan, port, 600)) return lan;
        if (remote != null && !remote.isEmpty() && canTcp(remote, port, 1500)) return remote;
        return (remote != null && !remote.isEmpty()) ? remote : lan;
    }

    private boolean canTcp(String host, int port, int timeoutMs) {
        try (java.net.Socket s = new java.net.Socket()) {
            s.connect(new java.net.InetSocketAddress(host, port), timeoutMs);
            return true;
        } catch (Exception e) {
            return false;
        }
    }

    @Override
    public void onDestroy() {
        stopSharing();
        super.onDestroy();
    }
}
