//go:build windows

package credentials

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"unsafe"
)

var advapi = syscall.NewLazyDLL("advapi32.dll")
var credRead = advapi.NewProc("CredReadW")
var credWrite = advapi.NewProc("CredWriteW")
var credDelete = advapi.NewProc("CredDeleteW")
var credFree = advapi.NewProc("CredFree")

type credential struct {
	Flags, Type             uint32
	TargetName, Comment     *uint16
	LastWritten             syscall.Filetime
	BlobSize                uint32
	Blob                    *byte
	Persist, AttributeCount uint32
	Attributes              uintptr
	TargetAlias, UserName   *uint16
}
type Windows struct {
	prefix string
}

func defaultAppDataDir() string {
	base, err := os.UserConfigDir()
	if err != nil || base == "" {
		return ""
	}
	return filepath.Clean(filepath.Join(base, "uart2llm"))
}

// New isolates non-default UART2LLM_DATA_DIR sandboxes with a hashed prefix
// while keeping the default %APPDATA%\uart2llm target name unchanged for
// backward compatibility with existing saved credentials.
func New(dir string) (Store, error) {
	prefix := "uart2llm/"
	if trimmed := strings.TrimSpace(dir); trimmed != "" {
		cleanDir := filepath.Clean(trimmed)
		defDir := defaultAppDataDir()
		if defDir == "" || !strings.EqualFold(cleanDir, defDir) {
			sum := sha256.Sum256([]byte(strings.ToLower(cleanDir)))
			prefix = "uart2llm-" + hex.EncodeToString(sum[:4]) + "/"
		}
	}
	return Windows{prefix: prefix}, nil
}
func (w Windows) target(key string) string {
	p := w.prefix
	if p == "" {
		p = "uart2llm/"
	}
	return p + key
}
func (w Windows) Get(key string) (string, error) {
	p, e := syscall.UTF16PtrFromString(w.target(key))
	if e != nil {
		return "", e
	}
	var c *credential
	r, _, e := credRead.Call(uintptr(unsafe.Pointer(p)), 1, 0, uintptr(unsafe.Pointer(&c)))
	if r == 0 {
		if e == syscall.Errno(1168) {
			return "", ErrNotFound
		}
		return "", fmt.Errorf("CredRead: %w", e)
	}
	defer credFree.Call(uintptr(unsafe.Pointer(c)))
	if c.BlobSize == 0 {
		return "", nil
	}
	return string(unsafe.Slice(c.Blob, int(c.BlobSize))), nil
}
func (w Windows) Set(key, value string) error {
	p, e := syscall.UTF16PtrFromString(w.target(key))
	if e != nil {
		return e
	}
	b := []byte(value)
	if len(b) > 2560 {
		return fmt.Errorf("credential exceeds Windows limit")
	}
	c := credential{Type: 1, TargetName: p, Persist: 2, BlobSize: uint32(len(b))}
	if len(b) > 0 {
		c.Blob = &b[0]
	}
	r, _, e := credWrite.Call(uintptr(unsafe.Pointer(&c)), 0)
	if r == 0 {
		return fmt.Errorf("CredWrite: %w", e)
	}
	return nil
}
func (w Windows) Delete(key string) error {
	p, e := syscall.UTF16PtrFromString(w.target(key))
	if e != nil {
		return e
	}
	r, _, e := credDelete.Call(uintptr(unsafe.Pointer(p)), 1, 0)
	if r == 0 && e != syscall.Errno(1168) {
		return e
	}
	return nil
}
