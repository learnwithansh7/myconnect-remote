# MyConnect Remote

Control your Windows PC from your phone — smoothly, securely, and with **zero paid servers**.

MyConnect pairs a fast **Go + WebRTC** host on your Windows PC with an **O+ Connect style mobile web interface** (and an optional native Android app project) so you can view your screen, control mouse & keyboard, sync clipboard, transfer files, toggle Privacy Mode, and lock/restart your PC from anywhere.

---

## Features

- **Low-latency screen streaming** — H.264 WebRTC via Go (`pion/webrtc/v4`) + FFmpeg hardware encoding (`h264_qsv` / fallback).
- **Live PC audio** — Stream audio directly to your phone with one-tap mute.
- **O+ Connect style right-side drawer** — Compact slide-in controls for:
  - **Quick actions:** Send to PC, Task Manager (`Ctrl+Shift+Esc`), Switch display (`Win+P`), Switch window (`Alt+Tab`), Lock screen, Restart, Power off.
  - **Remote control settings:** Private mode (black physical laptop screen), Unlock PC, Orientation, PC audio, HD quality toggle, Key sound, Touch / Trackpad mode.
- **Bottom-right quick dock** — One-tap floating **Virtual Mouse** and **Mini-Keyboard** buttons.
- **File transfer** — Send files directly from phone to `Downloads\MyConnect` (up to 500 MB, SHA-256 verified).
- **Shared clipboard** — Two-way text copy/paste between phone and PC.
- **Unattended Windows service (optional)** — Control Task Manager, UAC prompts, and Lock/Login Screen via `myconnect-svc.exe`.
- **Owner auth + optional 2FA (TOTP)** — Every remote endpoint is authenticated.
- **Zero-cost remote access** — Works from anywhere using **Tailscale Funnel** (free HTTPS).

---

## Project Structure

```text
myconnect-remote/
├── host-go/            # Go host server, WebRTC streamer, Windows service launcher
│   ├── web/            # Web UI (landing.html, index.html /app, pc.html /pc)
│   └── *.ps1           # PowerShell helpers to install/update/remove Windows service
├── android-app/        # Native Android app foundation (Phase 1: Health check & Diagnostics)
├── .gitignore          # Excludes personal data/, passwords, binaries, and build caches
├── LICENSE             # MIT License
└── README.md
```

---

## Easy Step-by-Step Setup (For Your Own PC)

### Step 1: Install Prerequisites on Windows 10/11
1. **Go (1.22+)** — https://go.dev/dl/
2. **FFmpeg** (must be available in `PATH`) — https://ffmpeg.org/download.html
3. **Tailscale** (free account, for HTTPS access from mobile data / anywhere) — https://tailscale.com/download

### Step 2: Clone the Repo & Build
Open **PowerShell** and run:

```powershell
git clone https://github.com/learnwithansh7/myconnect-remote.git
cd myconnect-remote\host-go

go build -o myconnect-host.exe .
go build -o myconnect-svc.exe .\cmd\myconnect-svc
```

### Step 3: Start the Host
**Option A — Quick Start (simple):**
Double-click `myconnect-host.exe` (or run `.\myconnect-host.exe` in PowerShell).

**Option B — Full Unattended Mode (recommended — works on Lock Screen & after reboot):**
Open **PowerShell as Administrator** inside `host-go`:

```powershell
.\install-service.ps1
```

To remove the service later:
```powershell
.\uninstall-service.ps1
```

### Step 4: Make It Accessible From Anywhere (Free HTTPS)
In PowerShell, run:

```powershell
tailscale funnel 8765
```

Tailscale prints your **own personal HTTPS URL**, like:
```text
https://your-pc-name.your-tailnet.ts.net
```

### Step 5: Create Your Account on Your PC
1. Open `http://127.0.0.1:8765/pc` in your PC browser.
2. Create your **owner account** (email + strong password).
3. *(Recommended)* Turn on **2FA (TOTP)** in the dashboard for extra security.

### Step 6: Connect From Your Phone
1. Open `https://your-pc-name.your-tailnet.ts.net/app` in Chrome on your phone.
2. Sign in with the **same email & password**.
3. Tap **Connect Screen** — your PC appears live!
   - Tap **`≡`** to open the compact right-side Settings drawer.
   - Use the **bottom-right Mouse / Keyboard buttons** anytime.
   - Uploaded files save automatically to `C:\Users\<YourName>\Downloads\MyConnect`.

---

## Optional: One-Tap Auto-Unlock PC

> **Security Warning:** Only use this if your MyConnect account has a strong password and **2FA enabled**.

Create a local file on your own PC (it is already in `.gitignore` and never leaves your computer):

```text
host-go\data\unlock_secret.txt
```

Put **only** your Windows login password/PIN inside that file. When you tap **Unlock PC** from the authenticated mobile settings drawer, the host wakes the lock screen, types it locally into `winlogon`, and presses `Enter`.

---

## Optional: Native Android App (`android-app/`)

The `android-app/` folder contains the native Android app foundation (Phase 1: Server setup, `/api/health` latency check, host specs, and live crash/debug logs).

1. Open `android-app/` in Android Studio (or build with Gradle 8.7+ and JDK 17).
2. Install on your phone (`minSdk 26`, Android 8.0+).
3. Enter your own Tailscale URL (`https://your-pc-name.your-tailnet.ts.net`) and tap **Save & Check**.

---

## Security Notes

- **Never commit `host-go/data/`** — it holds your accounts, sessions, logs, and optional unlock password.
- Always keep your own Tailscale URL private or protect your host with a strong password + **2FA**.
- All API routes validate ownership and enforce `Cache-Control: no-store` on web UI pages so mobile browsers always stay up to date.

---

## License

MIT License — see [LICENSE](LICENSE).
