// Package keystore persists API keys in a portable, password-encrypted JSON vault.
package keystore

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Vault states are determined without requesting a password or creating files.
const (
	StateUninitialized = "uninitialized"
	StateLocked        = "locked"
	StateUnlocked      = "unlocked"
	StateLegacy        = "legacy"
	StateInvalid       = "invalid"
)

const errKeyDuplicate = "ERR_KEY_DUPLICATE"

var (
	// ErrVaultLocked requires an explicit successful unlock before accessing records.
	ErrVaultLocked = errors.New("ERR_VAULT_LOCKED")
	// ErrVaultExists prevents setup/import from replacing any existing local file.
	ErrVaultExists = errors.New("ERR_VAULT_EXISTS")
	// ErrVaultExportSameFile rejects exporting to the active vault or a same-file alias.
	ErrVaultExportSameFile = errors.New("ERR_VAULT_EXPORT_SAME_FILE")

	errVaultUninitialized = errors.New("ERR_VAULT_UNINITIALIZED")
	errVaultLegacy        = errors.New("ERR_VAULT_LEGACY")
	errRecordNotFound     = errors.New("key record not found")
	errRecordChanged      = errors.New("ERR_KEY_RECORD_CHANGED")
)

// VaultStatus describes the file/session without revealing encrypted metadata.
// Reason is a fixed, non-secret code for invalid files or invalidated sessions.
type VaultStatus struct {
	State    string `json:"state"`
	FilePath string `json:"filePath"`
	Reason   string `json:"reason,omitempty"`
}

// Store serializes operations and retains only a derived key, public KDF parameters,
// and session/failure state. Passwords and plaintext record pools are never cached.
// Its zero value is ready for use; it must not be copied after first use.
type Store struct {
	mu                sync.Mutex
	key               []byte
	kdf               kdfParams
	path              string
	revision          [sha256.Size]byte
	info              os.FileInfo
	closed            bool
	unlockFailures    uint
	invalidatedReason string
}

// Record is a metadata-only snapshot. Its private fields contain only a redacted
// value and a revision-bound handle; Reveal reads the current vault on demand.
type Record struct {
	ID, Provider, Name, CreatedAt, UpdatedAt string
	maskedValue                              string
	store                                    *Store
	revision                                 [sha256.Size]byte
}

func (s *Store) recordFromStored(record storedKeyRecord) Record {
	return Record{
		ID: record.ID, Provider: record.Provider, Name: record.Name,
		CreatedAt: record.CreatedAt, UpdatedAt: record.UpdatedAt,
		maskedValue: maskKeyValue(record.Value), store: s, revision: s.revision,
	}
}

// Reveal returns plaintext only to the backend caller. A stale handle cannot reveal
// a newly edited key under old provider metadata (important for billable probes).
func (r Record) Reveal() (string, error) {
	if r.store == nil {
		return "", ErrVaultLocked
	}
	s := r.store
	s.mu.Lock()
	defer s.mu.Unlock()
	records, _, err := s.readUnlockedLocked()
	if err != nil {
		return "", err
	}
	defer clear(records)
	if r.revision != s.revision {
		return "", errRecordChanged
	}
	index := indexOf(records, r.ID)
	if index == -1 {
		return "", errRecordNotFound
	}
	return records[index].Value, nil
}

// Masked returns the snapshot's byte-based prefix/suffix redaction, never plaintext.
func (r Record) Masked() (string, error) {
	return r.maskedValue, nil
}

// Status inspects the local file and invalidates an unlocked session on any change.
// It never derives a key, creates storage, or attempts migration of legacy arrays.
func (s *Store) Status() (VaultStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := inspectLocalVault()
	status := VaultStatus{State: file.state, FilePath: file.path, Reason: file.reason}
	if err != nil {
		if s.key != nil {
			s.invalidateLocked("unavailable")
		}
		status.State, status.Reason = StateInvalid, "unavailable"
		return status, err
	}
	if s.key != nil {
		if s.matchesLocked(file) {
			status.State = StateUnlocked
			return status, nil
		}
		s.invalidateLocked(changeReason(file))
	}
	if s.invalidatedReason != "" {
		switch file.state {
		case StateUninitialized:
			// A file lost during this session is not a fresh installation. Do not
			// offer setup/import and accidentally recreate it until a fresh start.
			status.State, status.Reason = StateLocked, "file_missing"
		case StateLocked:
			status.Reason = "file_changed"
		}
	}
	return status, nil
}

// Setup creates an empty v3 vault without replacing anything, then unlocks it.
func (s *Store) Setup(password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	file, err := s.requireUninitializedLocked()
	if err != nil {
		return err
	}
	if err := validateNewPassword(password); err != nil {
		return err
	}
	params, err := newKDFParams()
	if err != nil {
		return err
	}
	key, err := deriveKey(password, params)
	if err != nil {
		return err
	}
	defer clear(key)
	data, err := encryptRecords([]storedKeyRecord{}, key, params)
	if err != nil {
		return err
	}
	if err := s.createVaultLocked(file.path, data); err != nil {
		return err
	}
	written, err := s.readWrittenLocked(file.path, data)
	if err != nil {
		return err
	}
	s.cacheSessionLocked(key, written)
	return nil
}

// Unlock authenticates and validates every record before opening a locked vault.
// If already unlocked, it only checks that the session file is unchanged; the
// supplied password is not reauthenticated.
// Attempts (including their cancellable failure backoff) are serialized by mu.
func (s *Store) Unlock(ctx context.Context, password string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return ErrVaultLocked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if s.key != nil {
		_, err := s.requireSessionFileLocked()
		return err
	}
	file, err := inspectLocalVault()
	if err != nil {
		return err
	}
	if file.state == StateUninitialized && s.invalidatedReason != "" {
		return ErrVaultLocked
	}
	if err := requireEncryptedVault(file); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	key, err := deriveKey(password, file.sealed.envelope.KDF)
	if err != nil {
		return err
	}
	defer clear(key)
	// PBKDF2 itself is synchronous; check cancellation on both sides and never
	// cache its result after cancellation. No detached KDF goroutines outlive Close.
	if err := ctx.Err(); err != nil {
		return err
	}
	records, err := decryptRecords(file.sealed, key)
	if err != nil {
		clear(key)
		if errors.Is(err, errVaultWrongPassword) {
			return s.failedUnlockLocked(ctx)
		}
		return err
	}
	clear(records)
	if err := ctx.Err(); err != nil {
		return err
	}
	current, err := inspectLocalVault()
	if err != nil || !sameVaultFile(file, current) {
		s.invalidateLocked(changeReason(current))
		return ErrVaultLocked
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	s.cacheSessionLocked(key, current)
	return nil
}

func (s *Store) failedUnlockLocked(ctx context.Context) error {
	if s.unlockFailures < 3 {
		s.unlockFailures++
	}
	delay := 500 * time.Millisecond << (s.unlockFailures - 1)
	timer := time.NewTimer(delay)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return errVaultWrongPassword
	}
}

// Close permanently closes this Store and best-effort clears owned key bytes.
// Queued calls cannot reopen it after shutdown. This cannot guarantee erasure of
// Go strings, runtime/crypto copies, or OS clipboard contents.
func (s *Store) Close() {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.clearSessionLocked()
	s.closed = true
	s.unlockFailures = 0
	s.invalidatedReason = ""
}

func (s *Store) clearSessionLocked() {
	clear(s.key)
	s.key = nil
	s.kdf = kdfParams{}
	s.path = ""
	s.revision = [sha256.Size]byte{}
	s.info = nil
}

func (s *Store) invalidateLocked(reason string) {
	s.clearSessionLocked()
	s.invalidatedReason = reason
}

func (s *Store) cacheSessionLocked(key []byte, file vaultFile) {
	s.clearSessionLocked()
	s.key = bytes.Clone(key)
	s.kdf = file.sealed.envelope.KDF
	s.path, s.revision, s.info = file.path, file.revision, file.info
	s.unlockFailures = 0
	s.invalidatedReason = ""
}

func changeReason(file vaultFile) string {
	if file.state == StateUninitialized {
		return "file_missing"
	}
	return "file_changed"
}

func sameVaultFile(first, second vaultFile) bool {
	return first.state == StateLocked && second.state == StateLocked &&
		first.path == second.path && first.revision == second.revision &&
		first.sealed.envelope.KDF == second.sealed.envelope.KDF && os.SameFile(first.info, second.info)
}

func (s *Store) matchesLocked(file vaultFile) bool {
	return s.key != nil && file.state == StateLocked && file.path == s.path &&
		file.revision == s.revision && file.sealed.envelope.KDF == s.kdf && os.SameFile(s.info, file.info)
}

func requireEncryptedVault(file vaultFile) error {
	switch file.state {
	case StateLocked:
		return nil
	case StateUninitialized:
		return errVaultUninitialized
	case StateLegacy:
		return errVaultLegacy
	default:
		return invalidVault(file.reason)
	}
}

func (s *Store) requireUninitializedLocked() (vaultFile, error) {
	if s.closed {
		return vaultFile{}, ErrVaultLocked
	}
	file, err := inspectLocalVault()
	if err != nil {
		if s.key != nil {
			s.invalidateLocked("unavailable")
		}
		return file, err
	}
	if s.key != nil && !s.matchesLocked(file) {
		s.invalidateLocked(changeReason(file))
		return file, ErrVaultLocked
	}
	if file.state != StateUninitialized {
		return file, ErrVaultExists
	}
	if s.invalidatedReason != "" {
		return file, ErrVaultLocked
	}
	return file, nil
}

func (s *Store) requireSessionFileLocked() (vaultFile, error) {
	if s.key == nil {
		return vaultFile{}, ErrVaultLocked
	}
	file, err := inspectLocalVault()
	if err != nil || !s.matchesLocked(file) {
		s.invalidateLocked(changeReason(file))
		return file, ErrVaultLocked
	}
	return file, nil
}

func (s *Store) readUnlockedLocked() ([]storedKeyRecord, vaultFile, error) {
	file, err := s.requireSessionFileLocked()
	if err != nil {
		return nil, file, err
	}
	records, err := decryptRecords(file.sealed, s.key)
	if err != nil {
		s.invalidateLocked("file_changed")
		return nil, file, ErrVaultLocked
	}
	return records, file, nil
}

func (s *Store) createVaultLocked(path string, data []byte) error {
	if err := prepareVaultDirectory(path); err != nil {
		return err
	}
	return writeFileAtomically(path, data, true, func() error {
		current, err := s.requireUninitializedLocked()
		if err != nil {
			return err
		}
		if current.path != path {
			return ErrVaultLocked
		}
		return nil
	})
}

func (s *Store) readWrittenLocked(path string, data []byte) (vaultFile, error) {
	file, err := inspectLocalVault()
	if err != nil || file.state != StateLocked || file.path != path || !bytes.Equal(data, file.data) {
		s.invalidateLocked(changeReason(file))
		return file, ErrVaultLocked
	}
	return file, nil
}

func (s *Store) saveLocked(records []storedKeyRecord) error {
	data, err := encryptRecords(records, s.key, s.kdf)
	if err != nil {
		return err
	}
	path := s.path
	err = protectVaultDirectory(path)
	if err == nil {
		err = writeFileAtomically(path, data, false, func() error {
			_, err := s.requireSessionFileLocked()
			return err
		})
	}
	if err != nil {
		// Even a staging failure must not leave a lost/replaced vault "unlocked".
		if _, sessionErr := s.requireSessionFileLocked(); sessionErr != nil {
			return sessionErr
		}
		return err
	}
	file, err := s.readWrittenLocked(path, data)
	if err != nil {
		return err
	}
	s.revision, s.info = file.revision, file.info
	return nil
}

// ImportFrom copies a validated v3 envelope byte-for-byte into an uninitialized
// local vault. Authentication waits for Unlock; imported ciphertext remains locked.
func (s *Store) ImportFrom(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	local, err := s.requireUninitializedLocked()
	if err != nil {
		return err
	}
	source, err := inspectVault(path)
	if err != nil {
		return err
	}
	if err := requireEncryptedVault(source); err != nil {
		return err
	}
	if err := s.createVaultLocked(local.path, source.data); err != nil {
		return err
	}
	if _, err := s.readWrittenLocked(local.path, source.data); err != nil {
		return err
	}
	s.unlockFailures = 0
	return nil
}

// ExportTo requires a valid unlocked session and copies its encrypted file unchanged.
// Selecting the active file (including a hard-link/symlink alias) is rejected with
// ErrVaultExportSameFile without overwriting it.
func (s *Store) ExportTo(path string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	records, source, err := s.readUnlockedLocked()
	if err != nil {
		return err
	}
	clear(records)
	same, err := sameExportDestination(path, source)
	if err != nil {
		return err
	}
	if same {
		return ErrVaultExportSameFile
	}
	err = writeFileAtomically(path, source.data, false, func() error {
		current, err := s.requireSessionFileLocked()
		if err != nil {
			return err
		}
		same, err := sameExportDestination(path, current)
		if err != nil {
			return err
		}
		if same {
			return ErrVaultExportSameFile
		}
		return nil
	})
	if err != nil {
		if _, sessionErr := s.requireSessionFileLocked(); sessionErr != nil {
			return sessionErr
		}
	}
	return err
}

func sameExportDestination(path string, source vaultFile) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	if err != nil {
		return false, vaultIOError("inspect export destination", err)
	}
	if !info.Mode().IsRegular() {
		return false, vaultIOError("inspect export destination", errors.New("destination is not a regular file"))
	}
	return os.SameFile(source.info, info), nil
}

// List returns metadata and masked values in file order, not a plaintext key pool.
func (s *Store) List() ([]Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	storedRecords, _, err := s.readUnlockedLocked()
	if err != nil {
		return nil, err
	}
	defer clear(storedRecords)
	records := make([]Record, 0, len(storedRecords))
	for _, record := range storedRecords {
		records = append(records, s.recordFromStored(record))
	}
	return records, nil
}

// Get returns the first matching record's metadata, without returning its key value.
func (s *Store) Get(id string) (Record, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	records, _, err := s.readUnlockedLocked()
	if err != nil {
		return Record{}, err
	}
	defer clear(records)
	index := indexOf(records, id)
	if index == -1 {
		return Record{}, errRecordNotFound
	}
	return s.recordFromStored(records[index]), nil
}

// Add trims frontend-validated input and saves a key unless it is a duplicate.
func (s *Store) Add(provider string, name string, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	provider = strings.TrimSpace(provider)
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	records, _, err := s.readUnlockedLocked()
	if err != nil {
		return err
	}
	defer func() { clear(records) }()
	if err := ensureUniqueKeyRecord(records, "", provider, name, value); err != nil {
		return err
	}
	now := time.Now()
	timestamp := now.Format(time.RFC3339)
	records = append(records, storedKeyRecord{
		ID: strconv.FormatInt(now.UnixNano(), 10), Provider: provider, Name: name, Value: value,
		CreatedAt: timestamp, UpdatedAt: timestamp,
	})
	return s.saveLocked(records)
}

// Update changes the first matching record. An empty value preserves its key;
// unchanged metadata with an empty value returns without rewriting the vault.
func (s *Store) Update(id string, provider string, name string, value string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	provider = strings.TrimSpace(provider)
	name = strings.TrimSpace(name)
	value = strings.TrimSpace(value)
	records, _, err := s.readUnlockedLocked()
	if err != nil {
		return err
	}
	defer clear(records)
	index := indexOf(records, id)
	if index == -1 {
		return errRecordNotFound
	}
	current := records[index]
	providerChanged := strings.TrimSpace(current.Provider) != provider
	nameChanged := strings.TrimSpace(current.Name) != name
	if !providerChanged && !nameChanged && value == "" {
		return nil
	}
	if value == "" {
		value = current.Value
	}
	if err := ensureUniqueKeyRecord(records, id, provider, name, value); err != nil {
		return err
	}
	current.Provider, current.Name, current.Value = provider, name, value
	current.UpdatedAt = time.Now().Format(time.RFC3339)
	records[index] = current
	return s.saveLocked(records)
}

// Delete removes every record matching the ID and rewrites the complete vault.
func (s *Store) Delete(id string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	records, _, err := s.readUnlockedLocked()
	if err != nil {
		return err
	}
	defer clear(records)
	nextRecords := make([]storedKeyRecord, 0, len(records))
	defer func() { clear(nextRecords) }()
	found := false
	for _, record := range records {
		if record.ID == id {
			found = true
			continue
		}
		nextRecords = append(nextRecords, record)
	}
	if !found {
		return errRecordNotFound
	}
	return s.saveLocked(nextRecords)
}

func indexOf(records []storedKeyRecord, id string) int {
	for index, record := range records {
		if record.ID == id {
			return index
		}
	}
	return -1
}

func ensureUniqueKeyRecord(records []storedKeyRecord, excludedID string, provider string, name string, value string) error {
	for _, record := range records {
		if record.ID != excludedID && strings.TrimSpace(record.Provider) == provider &&
			strings.TrimSpace(record.Name) == name && record.Value == value {
			return errors.New(errKeyDuplicate)
		}
	}
	return nil
}

func maskKeyValue(value string) string {
	const (
		prefixLength  = 10
		suffixLength  = 4
		fullMask      = "*****************"
		separatorMask = "***"
	)
	if len(value) <= prefixLength+suffixLength {
		return fullMask
	}
	return value[:prefixLength] + separatorMask + value[len(value)-suffixLength:]
}
