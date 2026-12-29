# Browser Extension

Rewind includes browser extensions for Chrome and Firefox that let you archive videos with one click while browsing.

## Download from Rewind

Open **Settings** and go to **Extension**. Download the Chrome zip or the Firefox add-on from that page. The files are built into the server, so there is nothing to clone or compile.

### Chrome / Edge

1. Download and extract the zip
2. Open `chrome://extensions`
3. Turn on **Developer mode**
4. Click **Load unpacked** and select the folder that contains `manifest.json`
5. Open the extension options, set the server to your Rewind site, and log in

Chrome does not install an extension from a website outside the Chrome Web Store. Load unpacked is the install step.

### Firefox

1. Download the add-on file
2. Open `about:debugging#/runtime/this-firefox`
3. Click **Load Temporary Add-on** and select the downloaded file
4. Open the extension options, set the server to your Rewind site, and log in

Firefox removes a temporary add-on when the browser restarts. A permanent install needs a signed add-on, or `xpinstall.signatures.required` set to `false` in `about:config`.

## From a checkout

Developers can still load the source tree:

- Chrome: **Load unpacked** on `extensions/chrome-extension-v3/`
- Firefox: **Load Temporary Add-on** on `extensions/firefox-extension/manifest.json`

Shared logic lives in `extensions/extension-common/`. After changing it, run `pnpm run extensions:sync`.

## Authentication

The extension opens the Rewind login page once, then keeps a token.

If it cannot connect:

1. **Server URL** — the extension options must point at this Rewind site
2. **Client ID** — localhost and private addresses accept any extension. On a public hostname, set `EXTENSION_ALLOWED_CLIENT_IDS` to the extension ID from `chrome://extensions` (Firefox uses `rewind@local`)
3. **Network** — the browser must be able to reach Rewind

## Usage

- **Toolbar button** — archive the current page
- **Live tab** — on a live stream, the popup can start an in-progress archive
- **Status** — the popup shows whether you are logged in

The extension sends the URL to Rewind, which creates a download job. Progress is on the Jobs page.
