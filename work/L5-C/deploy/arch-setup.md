# Laptop setup (Arch Linux, RTX 5070 Laptop 8 GB, Blackwell sm_120)

Do all of this at home on Friday. Venue Wi-Fi is for the demo, not for downloads.

## 1. Base packages

```bash
sudo pacman -S --needed go nodejs npm docker docker-compose ffmpeg tailscale caddy \
  python uv git make jq
sudo systemctl enable --now docker tailscaled
sudo usermod -aG docker "$USER"   # re-login
```

`uv` manages its own CPython (the worker pins `>=3.11,<3.13`), so Arch's system Python version does not matter.

## 2. NVIDIA driver + CUDA (optional GPU node)

Blackwell requires the open kernel modules.

```bash
sudo pacman -S --needed nvidia-open nvidia-utils cuda   # nvidia-open-dkms if you run a non-stock kernel
sudo reboot
nvidia-smi                                              # driver loaded, GPU visible
```

- **PyTorch:** do not use Arch's `python-pytorch-cuda`. Install official **cu128 (or newer) wheels** in the worker venv, which ship sm_120 kernels. `uv sync --extra gpu` does this, because `pyproject.toml` pins `torch` to the cu128 index.
  - Check: `uv run python -c "import torch; print(torch.cuda.is_available(), torch.cuda.get_arch_list())"`. The list must contain `sm_120`.
- **OCR:** use RapidOCR (PP-OCR on ONNX Runtime) on CPU. It's fast enough, and it avoids PaddlePaddle-GPU on Blackwell.
- **Performance:** `sudo nvidia-smi -pm 1`, `powerprofilesctl set performance`, and stay **on AC power**. Laptop GPUs throttle hard on battery.
- **Models:** pre-download them with `make models` (TODO in the L2/L5 packages) into `worker/models/` with sha256 checks.

## 3. Run the stack

```bash
make db        # Postgres 17 in Docker (deploy/docker-compose.yml)
make worker    # uv sync + uvicorn on 127.0.0.1:8090
make dev       # rodi-api :8080 + vite :5173
```

## 4. HTTPS for the phone camera (getUserMedia needs a secure context)

Ranked. Test all three on Friday night with the actual demo phone.

1. **Tailscale serve (primary).** The phone is on the same tailnet (Tailscale app, same account).
   ```bash
   sudo tailscale up
   tailscale serve --bg --https=443 http://127.0.0.1:5173   # dev (vite, proxies /api to :8080)
   # or for the built SPA served by Go:
   tailscale serve --bg --https=443 http://127.0.0.1:8080
   tailscale serve status                                    # -> https://<laptop>.<tailnet>.ts.net
   ```
   - You get a real Let's Encrypt cert.
   - It works through venue Wi-Fi client isolation: if direct traffic is blocked, it goes through DERP relays.
   - No request-body cap.
   - Enable "HTTPS certificates" + MagicDNS once in the admin console.
2. **cloudflared quick tunnel.** Use this for jury phones that are not on the tailnet (customer link / QR).
   ```bash
   cloudflared tunnel --url http://127.0.0.1:8080
   ```
   - It gives a public `https://*.trycloudflare.com`.
   - It needs venue Internet.
   - Request bodies are capped at 100 MB. Our walk-around video at 6 Mbps × 60 s is ~45 MB, so it fits.
3. **Laptop hotspot + Caddy `tls internal` (fully offline).**
   ```bash
   nmcli dev wifi hotspot ifname wlan0 ssid rodi-demo password 'rodi-demo-2026'
   caddy run --config deploy/Caddyfile.example
   ```
   Install Caddy's root CA on the Android phone (path in the Caddyfile). iOS is painful, so bring an Android phone.

`tailscale funnel` would also expose the app publicly. Prefer cloudflared for this, because it keeps the laptop's tailnet identity off the public Internet.

## 5. Android APK (tier 3, optional — only after L1–L3 and the PWA flow are green)

```bash
sudo pacman -S --needed jdk21-openjdk
# Android cmdline-tools (AUR: android-sdk-cmdline-tools-latest) then:
sdkmanager "platform-tools" "platforms;android-35" "build-tools;35.0.0"
cd web
npm i @capacitor/core @capacitor/cli @capacitor/android
npx cap init "Rodi Vision" es.rodi.vision --web-dir dist
npx cap add android
npm run build && npx cap sync android && (cd android && ./gradlew assembleDebug)
adb install -r android/app/build/outputs/apk/debug/app-debug.apk
```

- Point the app at the Tailscale HTTPS URL by setting `server.url` in `capacitor.config.ts` for dev. Alternatively, bundle `dist/` and call the API by absolute URL.
- Native camera plugins go behind `web/src/capture/native.ts`. Screens never change.

## 6. Demo-day checklist

- `nvidia-smi` is OK, the laptop is on AC, and `curl :8090/health` returns `ready`.
- Read the URL from `tailscale serve status` and open it on the phone: the camera permission prompt appears.
- The hotspot + Caddy fallback was tested at least once.
- `make demo-seed` (added by the L5 package) has loaded the 5 sample videos (backup if the live capture fails), and the screen recording of the full flow is on the desktop.
