package keystore

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
)

const (
	keyStoreDirectory = "LLM Key Manager"
	keyStoreFileName  = "keys.json"
)

// Only a missing initial directory entry means uninitialized; disappearance after
// opening/reading is an I/O failure, not permission to create a replacement.
var errVaultFileMissing = errors.New("vault file is absent")

// The entire array, including all metadata, exists on disk only inside the payload.
type storedKeyRecord struct {
	ID        string `json:"id"`
	Provider  string `json:"provider"`
	Name      string `json:"name"`
	Value     string `json:"value"`
	CreatedAt string `json:"createdAt"`
	UpdatedAt string `json:"updatedAt"`
}

type vaultFile struct {
	path     string
	state    string
	reason   string
	data     []byte
	info     os.FileInfo
	revision [sha256.Size]byte
	sealed   sealedVault
}

func vaultIOError(action string, err error) error {
	// Only filesystem errors reach here, never parser errors containing plaintext.
	return fmt.Errorf("ERR_VAULT_IO: %s: %w", action, err)
}

func inspectLocalVault() (vaultFile, error) {
	path, err := filePath()
	if err != nil {
		return vaultFile{}, vaultIOError("locate vault", err)
	}
	return inspectVault(path)
}

func inspectVault(path string) (vaultFile, error) {
	file := vaultFile{path: path, state: StateInvalid}
	data, info, err := readBoundedFile(path)
	if errors.Is(err, errVaultFileMissing) {
		file.state = StateUninitialized
		return file, nil
	}
	if err != nil {
		var invalid *invalidVaultError
		if errors.As(err, &invalid) {
			file.reason = invalid.reason
			return file, nil
		}
		file.reason = "unavailable"
		return file, vaultIOError("read vault", err)
	}
	file.data, file.info = data, info
	trimmed := bytes.TrimSpace(data)
	if len(trimmed) > 0 && trimmed[0] == '[' && json.Valid(trimmed) {
		file.state, file.reason = StateLegacy, "legacy_format"
		return file, nil
	}
	file.sealed, err = decodeEnvelope(data)
	if err != nil {
		var invalid *invalidVaultError
		if errors.As(err, &invalid) {
			file.reason = invalid.reason
			return file, nil
		}
		return file, err
	}
	file.state = StateLocked
	file.revision = sha256.Sum256(data)
	return file, nil
}

func readBoundedFile(path string) ([]byte, os.FileInfo, error) {
	// Refuse directories, devices and symlinks, including dangling links. In particular,
	// an existing dangling local link must never be mistaken for an uninitialized vault.
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil, errVaultFileMissing
	}
	if err != nil {
		return nil, nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil, invalidVault("not_regular_file")
	}
	if info.Size() > maxVaultFileBytes {
		return nil, nil, invalidVault("too_large")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, err
	}
	defer file.Close()
	openedInfo, err := file.Stat()
	if err != nil {
		return nil, nil, err
	}
	if !openedInfo.Mode().IsRegular() || !os.SameFile(info, openedInfo) {
		return nil, nil, errors.New("vault file changed while opening")
	}
	data, err := io.ReadAll(io.LimitReader(file, maxVaultFileBytes+1))
	if err != nil {
		return nil, nil, err
	}
	if len(data) > maxVaultFileBytes {
		return nil, nil, invalidVault("too_large")
	}
	currentInfo, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !os.SameFile(openedInfo, currentInfo) || openedInfo.Size() != currentInfo.Size() ||
		!openedInfo.ModTime().Equal(currentInfo.ModTime()) {
		return nil, nil, errors.New("vault file changed while reading")
	}
	return data, currentInfo, nil
}

func prepareVaultDirectory(path string) error {
	directory := filepath.Dir(path)
	if err := os.MkdirAll(directory, 0o700); err != nil {
		return vaultIOError("create vault directory", err)
	}
	return protectVaultDirectory(path)
}

func protectVaultDirectory(path string) error {
	// Request owner-only permissions on existing storage too, without recreating a
	// lost directory. Chmod failure is fatal; permission semantics differ on Windows.
	if err := os.Chmod(filepath.Dir(path), 0o700); err != nil {
		return vaultIOError("protect vault directory", err)
	}
	return nil
}

// writeFileAtomically stages only ciphertext in the destination directory. A final
// precondition check runs after Sync/Close, immediately before publication. Mutations
// and exports use Rename. First creation uses Link's atomic no-replace semantics:
// Rename alone could overwrite a vault that appeared after the existence check.
// Parent-directory Sync is best effort after publication; it cannot guarantee
// power-loss durability and must not turn a committed write into an error.
func writeFileAtomically(path string, data []byte, createOnly bool, beforeCommit func() error) error {
	directory := filepath.Dir(path)
	tempFile, err := os.CreateTemp(directory, ".keys-*.tmp") // requests mode 0600
	if err != nil {
		return vaultIOError("create encrypted temporary file", err)
	}
	tempPath := tempFile.Name()
	defer func() { _ = os.Remove(tempPath) }()

	if _, err := tempFile.Write(data); err != nil {
		_ = tempFile.Close()
		return vaultIOError("write encrypted temporary file", err)
	}
	if err := tempFile.Sync(); err != nil {
		_ = tempFile.Close()
		return vaultIOError("sync encrypted temporary file", err)
	}
	if err := tempFile.Close(); err != nil {
		return vaultIOError("close encrypted temporary file", err)
	}
	if err := beforeCommit(); err != nil {
		return err
	}
	if createOnly {
		if err := os.Link(tempPath, path); err != nil {
			if errors.Is(err, os.ErrExist) {
				return ErrVaultExists
			}
			return vaultIOError("create vault without replacing existing data", err)
		}
		_ = os.Remove(tempPath)
	} else if err := os.Rename(tempPath, path); err != nil {
		return vaultIOError("replace encrypted file", err)
	}
	// Publication has committed. Ignore directory sync failures on unsupported
	// operating systems/filesystems rather than reporting the write as failed.
	if dir, err := os.Open(directory); err == nil {
		defer dir.Close()
		_ = dir.Sync()
	}
	return nil
}

// keyStoreBaseDir preserves Windows' historical LOCALAPPDATA path. UserConfigDir
// supplies Application Support on macOS and the platform configuration path on Linux.
func keyStoreBaseDir() (string, error) {
	if runtime.GOOS == "windows" {
		localAppData := strings.TrimSpace(os.Getenv("LOCALAPPDATA"))
		if localAppData == "" {
			return "", errors.New("LOCALAPPDATA is not set")
		}
		return localAppData, nil
	}
	return os.UserConfigDir()
}

func filePath() (string, error) {
	baseDir, err := keyStoreBaseDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(baseDir, keyStoreDirectory, keyStoreFileName), nil
}
