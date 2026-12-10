package espflash

import (
	"archive/tar"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	_ "embed"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
)

//go:embed assets/esp32s3-universal.tar.gz
var embeddedUniversalArchive []byte

// EmbeddedManifest describes metadata and SHA-256 digests of the embedded universal firmware.
type EmbeddedManifest struct {
	Version   string            `json:"version"`
	Transport string            `json:"transport"`
	Chip      string            `json:"chip"`
	SHA256    map[string]string `json:"sha256"`
}

func readEmbeddedArchive() (EmbeddedManifest, map[string][]byte, error) {
	if len(embeddedUniversalArchive) == 0 {
		return EmbeddedManifest{}, nil, errors.New("embedded universal firmware archive is empty")
	}
	gz, err := gzip.NewReader(bytes.NewReader(embeddedUniversalArchive))
	if err != nil {
		return EmbeddedManifest{}, nil, fmt.Errorf("open embedded firmware gzip: %w", err)
	}
	defer gz.Close()

	files := make(map[string][]byte, 8)
	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return EmbeddedManifest{}, nil, fmt.Errorf("read embedded firmware tar: %w", err)
		}
		if hdr.Typeflag == tar.TypeDir {
			continue
		}
		clean := path.Clean(strings.TrimPrefix(hdr.Name, "./"))
		if clean == "." || strings.HasPrefix(clean, "..") || path.IsAbs(clean) {
			return EmbeddedManifest{}, nil, fmt.Errorf("invalid embedded archive path %q", hdr.Name)
		}
		data, err := io.ReadAll(io.LimitReader(tr, 16*1024*1024))
		if err != nil {
			return EmbeddedManifest{}, nil, fmt.Errorf("read embedded member %s: %w", clean, err)
		}
		files[clean] = data
	}

	rawManifest, ok := files["manifest.json"]
	if !ok {
		return EmbeddedManifest{}, nil, errors.New("embedded firmware archive missing manifest.json")
	}
	var manifest EmbeddedManifest
	if err := json.Unmarshal(rawManifest, &manifest); err != nil {
		return EmbeddedManifest{}, nil, fmt.Errorf("parse embedded manifest.json: %w", err)
	}
	for name, expectedHash := range manifest.SHA256 {
		data, exists := files[name]
		if !exists {
			return EmbeddedManifest{}, nil, fmt.Errorf("embedded firmware missing %s", name)
		}
		sum := sha256.Sum256(data)
		if !strings.EqualFold(hex.EncodeToString(sum[:]), expectedHash) {
			return EmbeddedManifest{}, nil, fmt.Errorf("embedded firmware checksum mismatch on %s", name)
		}
	}
	return manifest, files, nil
}

// LoadEmbeddedBundle extracts the built-in universal ESP32-S3 firmware bundle in memory.
func LoadEmbeddedBundle() (*Bundle, EmbeddedManifest, error) {
	manifest, files, err := readEmbeddedArchive()
	if err != nil {
		return nil, EmbeddedManifest{}, err
	}
	rawArgs, ok := files["flasher_args.json"]
	if !ok {
		return nil, EmbeddedManifest{}, errors.New("embedded firmware archive missing flasher_args.json")
	}
	bundle, err := buildBundle("embedded://esp32s3-universal", rawArgs, func(relFile string) ([]byte, string, error) {
		clean := path.Clean(relFile)
		if clean == "." || strings.HasPrefix(clean, "..") || path.IsAbs(clean) {
			return nil, "", fmt.Errorf("unsafe embedded segment path %q", relFile)
		}
		data, exists := files[clean]
		if !exists {
			return nil, "", fmt.Errorf("embedded archive missing %s", clean)
		}
		return data, path.Base(clean), nil
	})
	if err != nil {
		return nil, EmbeddedManifest{}, err
	}
	return bundle, manifest, nil
}

// LoadEmbeddedAppImage returns the main uart2llm.bin application image from the embedded archive for OTA upgrades.
func LoadEmbeddedAppImage() ([]byte, EmbeddedManifest, error) {
	manifest, files, err := readEmbeddedArchive()
	if err != nil {
		return nil, EmbeddedManifest{}, err
	}
	img, ok := files["uart2llm.bin"]
	if !ok || len(img) == 0 {
		return nil, EmbeddedManifest{}, errors.New("embedded firmware archive missing uart2llm.bin")
	}
	return img, manifest, nil
}
