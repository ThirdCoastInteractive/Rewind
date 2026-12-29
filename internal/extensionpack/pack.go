package extensionpack

import (
	"archive/zip"
	"bytes"
	"io/fs"
	"path"
	"strings"

	"thirdcoast.systems/rewind/extensions"
)

const (
	chromeInstall = `Rewind for Chrome and Edge

1. Extract this zip.
2. Open chrome://extensions
3. Turn on Developer mode.
4. Click Load unpacked and select the folder that contains manifest.json.
5. Open the extension options, set the server to the Rewind site you downloaded this from, and log in.

On localhost and private addresses that is enough. On a public hostname, add the extension ID from chrome://extensions to EXTENSION_ALLOWED_CLIENT_IDS on the server.
`

	firefoxInstall = `Rewind for Firefox

1. Open about:debugging#/runtime/this-firefox
2. Click Load Temporary Add-on.
3. Select the downloaded rewind-firefox.xpi file.
4. Open the extension options, set the server to the Rewind site you downloaded this from, and log in.

Firefox removes a temporary add-on when the browser restarts. On a public hostname, add rewind@local to EXTENSION_ALLOWED_CLIENT_IDS on the server.
`
)

// ChromeArchive is a zip of the Chrome extension. Extracting it produces the folder Load unpacked expects.
func ChromeArchive() ([]byte, error) {
	return archive("chrome-extension-v3", chromeInstall)
}

// FirefoxArchive is an unsigned add-on package. Firefox can load it as a temporary add-on.
func FirefoxArchive() ([]byte, error) {
	return archive("firefox-extension", firefoxInstall)
}

func archive(root, install string) ([]byte, error) {
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)

	err := fs.WalkDir(extensions.FS, root, func(name string, entry fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if entry.IsDir() {
			return nil
		}
		base := path.Base(name)
		if strings.EqualFold(base, "README.md") || strings.HasPrefix(base, ".") {
			return nil
		}
		rel := strings.TrimPrefix(name, root)
		rel = strings.TrimPrefix(rel, "/")
		if rel == "" || strings.Contains(rel, "..") {
			return nil
		}

		body, err := fs.ReadFile(extensions.FS, name)
		if err != nil {
			return err
		}
		w, err := zw.Create(rel)
		if err != nil {
			return err
		}
		_, err = w.Write(body)
		return err
	})
	if err != nil {
		_ = zw.Close()
		return nil, err
	}

	w, err := zw.Create("INSTALL.txt")
	if err != nil {
		_ = zw.Close()
		return nil, err
	}
	if _, err := w.Write([]byte(install)); err != nil {
		_ = zw.Close()
		return nil, err
	}
	if err := zw.Close(); err != nil {
		return nil, err
	}
	return buf.Bytes(), nil
}
