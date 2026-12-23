// Development/CI packaging tool; never installed or run by an end user.
package main

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"github.com/fased-ai/fased-app/internal/appicon"
	"github.com/fased-ai/fased-app/internal/bundle"
	"github.com/fased-ai/fased-app/internal/core"
	"html"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"time"
)

func main() {
	if e := run(); e != nil {
		fmt.Fprintln(os.Stderr, e)
		os.Exit(1)
	}
}
func run() error {
	return runArgs(os.Args[1:])
}
func runArgs(args []string) error {
	packageFlags := flag.NewFlagSet("fased-package", flag.ContinueOnError)
	engine := packageFlags.String("engine", ".evidence/bin/fased-app", "native core binary")
	desktop := packageFlags.String("desktop", "", "optional matching native desktop binary")
	out := packageFlags.String("out", ".evidence/packages", "generated package output directory")
	source := packageFlags.String("source", "working-tree", "source revision identity")
	releaseFormat := packageFlags.Bool("ubuntu-release-format", false, "headless Ubuntu schema2 format only; no publisher authentication or publication")
	if err := packageFlags.Parse(args); err != nil {
		return err
	}
	if packageFlags.NArg() != 0 {
		return fmt.Errorf("unexpected packaging argument")
	}
	if *releaseFormat {
		commit, err := hex.DecodeString(*source)
		if runtime.GOOS != "linux" || (runtime.GOARCH != "amd64" && runtime.GOARCH != "arm64") || *desktop != "" || err != nil || len(commit) != 20 || hex.EncodeToString(commit) != *source {
			return fmt.Errorf("release format requires headless supported Linux architecture and an explicit canonical source commit")
		}
	}
	if e := os.MkdirAll(*out, 0700); e != nil {
		return e
	}
	en, dn := bundle.Names()
	name := "fased-app-" + runtime.GOOS + "-" + runtime.GOARCH
	stage := filepath.Join(*out, name)
	if _, e := os.Lstat(stage); !os.IsNotExist(e) {
		return fmt.Errorf("package staging already exists; inspect/remove only prior generated output: %s", stage)
	}
	if e := os.Mkdir(stage, 0700); e != nil {
		return e
	}
	defer os.RemoveAll(stage)
	payload := stage
	prefix := name
	if runtime.GOOS == "darwin" && *desktop != "" {
		prefix = "Fased App.app"
		payload = filepath.Join(stage, "Contents", "MacOS")
		resources := filepath.Join(stage, "Contents", "Resources")
		if e := os.MkdirAll(payload, 0700); e != nil {
			return e
		}
		if e := os.MkdirAll(resources, 0700); e != nil {
			return e
		}
		if e := os.WriteFile(filepath.Join(resources, "fased-app.icns"), appicon.ICNS(), 0600); e != nil {
			return e
		}
		if e := os.WriteFile(filepath.Join(stage, "Contents", "Info.plist"), []byte(renderMacOSInfoPlist(core.Version)), 0600); e != nil {
			return e
		}
	}
	files := map[string]string{en: *engine, "LICENSE": "LICENSE", "NOTICE": "NOTICE"}
	for name, source := range bundle.PlatformFiles() {
		files[name] = source
	}
	if *desktop != "" {
		files[dn] = *desktop
	}
	m := bundle.Manifest{Schema: 1, Platform: runtime.GOOS, Arch: runtime.GOARCH, Version: core.Version, Source: *source, Desktop: *desktop != "", UnsignedEngineering: true, Files: map[string]bundle.File{}}
	if *releaseFormat {
		m.Schema, m.UnsignedEngineering = 2, false
	}
	for n, p := range files {
		src, e := os.Open(p)
		if e != nil {
			return e
		}
		dst, e := os.OpenFile(filepath.Join(payload, n), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0700)
		if e != nil {
			src.Close()
			return e
		}
		_, e = io.Copy(dst, src)
		src.Close()
		closeErr := dst.Close()
		if e != nil {
			return e
		}
		if closeErr != nil {
			return closeErr
		}
		id, e := bundle.Inspect(filepath.Join(payload, n))
		if e != nil {
			return e
		}
		m.Files[n] = id
	}
	guide := []byte("Unsigned engineering package. This is not a signed public release.\n" +
		"Terminal: ./" + en + " install --bundle . --interactive\n" +
		"Optional: --bundle-sha256 <independently obtained bundle.json SHA-256>.\n" +
		"Remote Linux: use the separate verified server installer (install.sh --server) on the server.\n" +
		"See https://github.com/fased-ai/fased-app/blob/main/docs/install.md for host requirements.\n" +
		"See LICENSE and NOTICE in this bundle for licensing and attribution.\n")
	if *desktop != "" {
		guide = append(guide, "Desktop: open the bundled Fased desktop client and approve installation for this OS user.\n"...)
	}
	if *releaseFormat {
		guide = []byte("Ubuntu release-format package; this format establishes no publisher authentication or publication.\nStable version/source eligibility and release approval are separate admission requirements.\nNo signer, wallet, update service or permission is installed by packaging.\n")
	}
	if e := os.WriteFile(filepath.Join(payload, "INSTALL.txt"), guide, 0600); e != nil {
		return e
	}
	guideID, e := bundle.Inspect(filepath.Join(payload, "INSTALL.txt"))
	if e != nil {
		return e
	}
	m.Files["INSTALL.txt"] = guideID
	b, e := json.MarshalIndent(m, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(payload, "bundle.json"), append(b, '\n'), 0600); e != nil {
		return e
	}
	if _, e = bundle.Verify(payload); e != nil {
		return e
	}
	ext := ".tar.gz"
	if runtime.GOOS != "linux" {
		ext = ".zip"
	}
	target := filepath.Join(*out, name+ext)
	f, e := os.OpenFile(target, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if e != nil {
		return e
	}
	success := false
	defer func() {
		f.Close()
		if !success {
			os.Remove(target)
		}
	}()
	paths := []string{}
	if e = filepath.WalkDir(stage, func(p string, d os.DirEntry, e error) error {
		if e != nil {
			return e
		}
		if !d.IsDir() {
			paths = append(paths, p)
		}
		return nil
	}); e != nil {
		return e
	}
	sort.Strings(paths)
	if ext == ".zip" {
		w := zip.NewWriter(f)
		for _, p := range paths {
			rel, _ := filepath.Rel(stage, p)
			h := &zip.FileHeader{Name: filepath.ToSlash(filepath.Join(prefix, rel)), Method: zip.Deflate}
			h.SetMode(0700)
			entry, e := w.CreateHeader(h)
			if e != nil {
				return e
			}
			if e = copyTo(entry, p); e != nil {
				return e
			}
		}
		e = w.Close()
	} else {
		g := gzip.NewWriter(f)
		w := tar.NewWriter(g)
		for _, p := range paths {
			i, e := os.Stat(p)
			if e != nil {
				return e
			}
			rel, _ := filepath.Rel(stage, p)
			h := &tar.Header{Name: filepath.ToSlash(filepath.Join(prefix, rel)), Size: i.Size(), Mode: 0700, ModTime: time.Unix(0, 0)}
			if e = w.WriteHeader(h); e != nil {
				return e
			}
			if e = copyTo(w, p); e != nil {
				return e
			}
		}
		if e = w.Close(); e == nil {
			e = g.Close()
		}
	}
	if e != nil {
		return e
	}
	if e = f.Sync(); e != nil {
		return e
	}
	if e = f.Close(); e != nil {
		return e
	}
	id, e := bundle.Inspect(target)
	if e != nil {
		return e
	}
	manifestID, e := bundle.Inspect(filepath.Join(payload, "bundle.json"))
	if e != nil {
		return e
	}
	receipt := map[string]any{"archive": target, "identity": id, "manifestIdentity": manifestID, "manifest": m, "publicRelease": false}
	b, e = json.MarshalIndent(receipt, "", "  ")
	if e != nil {
		return e
	}
	if e = os.WriteFile(filepath.Join(*out, name+".json"), append(b, '\n'), 0600); e != nil {
		return e
	}
	success = true
	fmt.Println(target)
	return nil
}
func renderMacOSInfoPlist(version string) string {
	v := html.EscapeString(version)
	if v == "" {
		v = "0.0.0"
	}
	return `<?xml version="1.0" encoding="UTF-8"?>` +
		`<!DOCTYPE plist PUBLIC "-//Apple//DTD PLIST 1.0//EN" "http://www.apple.com/DTDs/PropertyList-1.0.dtd">` +
		`<plist version="1.0"><dict>` +
		`<key>CFBundleIdentifier</key><string>org.fased.app</string>` +
		`<key>CFBundleName</key><string>Fased App</string>` +
		`<key>CFBundleDisplayName</key><string>Fased App</string>` +
		`<key>CFBundleExecutable</key><string>fased-desktop</string>` +
		`<key>CFBundleIconFile</key><string>fased-app.icns</string>` +
		`<key>CFBundlePackageType</key><string>APPL</string>` +
		`<key>CFBundleShortVersionString</key><string>` + v + `</string>` +
		`<key>CFBundleVersion</key><string>` + v + `</string>` +
		`<key>NSHighResolutionCapable</key><true/>` +
		`<key>NSMicrophoneUsageDescription</key><string>Fased uses the microphone only when you start voice input in Chat.</string>` +
		`<key>NSSpeechRecognitionUsageDescription</key><string>Fased uses speech recognition only when you start voice input in Chat.</string>` +
		`</dict></plist>`
}

func copyTo(w io.Writer, path string) error {
	f, e := os.Open(path)
	if e != nil {
		return e
	}
	defer f.Close()
	_, e = io.Copy(w, f)
	return e
}
