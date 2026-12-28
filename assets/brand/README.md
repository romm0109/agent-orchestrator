# Brand mark

Every PullCrew icon and logo comes from [`pullcrew.svg`](pullcrew.svg), three
paths pulled together into one, on a 100 grid. Change it, rerun the script, and commit the
outputs. Never edit an output by hand.

```sh
node scripts/generate-brand-assets.mjs
```

It needs the `frontend/` packages and a Chromium that Playwright can start; set
`CHROMIUM_PATH` to use another one. The deep teal tile is `TILE` in
[`scripts/generate-brand-assets.mjs`](../../scripts/generate-brand-assets.mjs).

## Outputs

| File | Used by |
| --- | --- |
| `frontend/assets/icon.icns` | macOS app icon, the dmg volume icon and the dictation helper, 16 to 1024 px. |
| `frontend/assets/icon.png`, `icon.ico` | Linux packages and window icon, Windows installer and executable. |
| `frontend/assets/icon-dev.png` | Dock icon of unpackaged (dev) runs, with the DEV badge. |
| `frontend/assets/ao-mascot.svg` | App UI: sidebar brand, startup loader, first run. |
| `frontend/assets/ao-logo.svg`, `assets/ao-logo.svg` | The mark on its own. |
| `frontend/assets/tray*Template*.png` | Menu bar template icons. |
| `frontend/src/renderer/assets/{ao-logo,ao-qr-logo,app-icon}.png` | In-app logo and the centre of the Connect Mobile QR code. |
| `frontend/src/browser-extension/icons/icon-*.png` | Browser Bridge extension. |
| `docs/assets/readme/logo.png` | Repository README header. |
| `packages/mobile/assets/*.png` | Phone app icon, Android adaptive icon, notification icon, splash and in-app mark. |
