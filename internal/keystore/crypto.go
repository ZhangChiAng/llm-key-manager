package keystore

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/pbkdf2"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"unicode/utf8"
)

const (
	vaultVersion        = 3
	kdfAlgorithm        = "pbkdf2-sha256"
	cipherAlgorithm     = "aes-256-gcm"
	defaultIterations   = 600000
	minIterations       = 100000
	maxIterations       = 10000000
	keySize             = 32
	saltSize            = 32
	maxSaltSize         = 64
	nonceSize           = 12
	tagSize             = 16
	maxPasswordBytes    = 4096
	maxPlaintextBytes   = 8 << 20
	maxVaultFileBytes   = 16 << 20
	maxRecords          = 10000
	maxRecordFieldBytes = 64 << 10
)

var (
	errVaultPasswordInvalid = errors.New("ERR_VAULT_PASSWORD_INVALID: use at least 8 Unicode characters, not only whitespace, and at most 4096 UTF-8 bytes")
	errVaultWrongPassword   = errors.New("ERR_VAULT_WRONG_PASSWORD: incorrect password or damaged/tampered vault")
	errVaultCrypto          = errors.New("ERR_VAULT_CRYPTO")
)

// Format errors contain only fixed reason codes, never JSON values or key material.
// Status exposes the same reason separately for frontend messaging.
type invalidVaultError struct {
	reason string
}

func (e *invalidVaultError) Error() string {
	return "ERR_VAULT_INVALID: " + e.reason
}

func invalidVault(reason string) error {
	return &invalidVaultError{reason: reason}
}

type kdfParams struct {
	Algo       string `json:"algo"`
	Iterations int    `json:"iterations"`
	Salt       string `json:"salt"`
}

type cipherParams struct {
	Algo  string `json:"algo"`
	Nonce string `json:"nonce"`
}

type vaultEnvelope struct {
	Version int          `json:"version"`
	KDF     kdfParams    `json:"kdf"`
	Cipher  cipherParams `json:"cipher"`
	Payload string       `json:"payload"`
}

// sealedVault is transient, validated ciphertext; none of its fields are plaintext.
type sealedVault struct {
	envelope   vaultEnvelope
	nonce      []byte
	ciphertext []byte
}

func validateNewPassword(password string) error {
	if !utf8.ValidString(password) || len(password) > maxPasswordBytes ||
		utf8.RuneCountInString(password) < 8 || strings.TrimSpace(password) == "" {
		return errVaultPasswordInvalid
	}
	return nil
}

func newKDFParams() (kdfParams, error) {
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return kdfParams{}, errVaultCrypto
	}
	return kdfParams{
		Algo: kdfAlgorithm, Iterations: defaultIterations,
		Salt: base64.StdEncoding.EncodeToString(salt),
	}, nil
}

func decodeBase64(value string, minimum, maximum int, reason string) ([]byte, error) {
	if len(value) > base64.StdEncoding.EncodedLen(maximum) {
		return nil, invalidVault(reason)
	}
	decoded, err := base64.StdEncoding.Strict().DecodeString(value)
	if err != nil || len(decoded) < minimum || len(decoded) > maximum ||
		base64.StdEncoding.EncodeToString(decoded) != value {
		return nil, invalidVault(reason)
	}
	return decoded, nil
}

func decodeKDF(params kdfParams) ([]byte, error) {
	if params.Algo != kdfAlgorithm {
		return nil, invalidVault("unsupported_kdf")
	}
	if params.Iterations < minIterations || params.Iterations > maxIterations {
		return nil, invalidVault("invalid_iterations")
	}
	return decodeBase64(params.Salt, 16, maxSaltSize, "invalid_salt")
}

func deriveKey(password string, params kdfParams) ([]byte, error) {
	// Password bytes are used exactly as entered, including surrounding whitespace.
	// Go strings and the crypto implementation's internal copies cannot be zeroized.
	if len(password) > maxPasswordBytes {
		return nil, errVaultPasswordInvalid
	}
	salt, err := decodeKDF(params)
	if err != nil {
		return nil, err
	}
	key, err := pbkdf2.Key(sha256.New, password, salt, params.Iterations, keySize)
	if err != nil {
		clear(key)
		return nil, errVaultCrypto
	}
	return key, nil
}

func decodeEnvelope(data []byte) (sealedVault, error) {
	if len(data) > maxVaultFileBytes {
		return sealedVault{}, invalidVault("too_large")
	}
	// Inspect the version independently so unsupported formats have a useful reason,
	// even if their other fields differ from v3. Never return JSON parser errors.
	var header struct {
		Version *int `json:"version"`
	}
	if err := json.Unmarshal(data, &header); err != nil || header.Version == nil {
		return sealedVault{}, invalidVault("malformed")
	}
	if *header.Version != vaultVersion {
		return sealedVault{}, invalidVault("unsupported_version")
	}

	var envelope vaultEnvelope
	decoder := json.NewDecoder(bytes.NewReader(data))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&envelope); err != nil {
		return sealedVault{}, invalidVault("malformed")
	}
	if _, err := decodeKDF(envelope.KDF); err != nil {
		return sealedVault{}, err
	}
	if envelope.Cipher.Algo != cipherAlgorithm {
		return sealedVault{}, invalidVault("unsupported_cipher")
	}
	nonce, err := decodeBase64(envelope.Cipher.Nonce, nonceSize, nonceSize, "invalid_nonce")
	if err != nil {
		return sealedVault{}, err
	}
	ciphertext, err := decodeBase64(envelope.Payload, tagSize, maxPlaintextBytes+tagSize, "invalid_payload")
	if err != nil {
		return sealedVault{}, err
	}
	return sealedVault{envelope: envelope, nonce: nonce, ciphertext: ciphertext}, nil
}

// authenticatedData is canonical compact JSON in this exact field order:
// {"version":3,"kdf":{"algo":...,"iterations":...,"salt":...},"cipher":{"algo":...}}.
// All KDF parameters are bound to the ciphertext. GCM authenticates its nonce itself.
func authenticatedData(envelope vaultEnvelope) ([]byte, error) {
	return json.Marshal(struct {
		Version int       `json:"version"`
		KDF     kdfParams `json:"kdf"`
		Cipher  struct {
			Algo string `json:"algo"`
		} `json:"cipher"`
	}{
		Version: envelope.Version,
		KDF:     envelope.KDF,
		Cipher: struct {
			Algo string `json:"algo"`
		}{Algo: envelope.Cipher.Algo},
	})
}

func vaultCipher(key []byte) (cipher.AEAD, error) {
	if len(key) != keySize {
		return nil, errVaultCrypto
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, errVaultCrypto
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, errVaultCrypto
	}
	return gcm, nil
}

func encryptRecords(records []storedKeyRecord, key []byte, params kdfParams) ([]byte, error) {
	if err := validateRecords(records); err != nil {
		return nil, err
	}
	plaintext, err := json.Marshal(records)
	if err != nil {
		return nil, invalidVault("invalid_records")
	}
	defer clear(plaintext)
	if len(plaintext) > maxPlaintextBytes {
		return nil, invalidVault("too_large")
	}
	gcm, err := vaultCipher(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, errVaultCrypto
	}
	envelope := vaultEnvelope{
		Version: vaultVersion,
		KDF:     params,
		Cipher:  cipherParams{Algo: cipherAlgorithm, Nonce: base64.StdEncoding.EncodeToString(nonce)},
	}
	aad, err := authenticatedData(envelope)
	if err != nil {
		return nil, errVaultCrypto
	}
	envelope.Payload = base64.StdEncoding.EncodeToString(gcm.Seal(nil, nonce, plaintext, aad))
	return json.MarshalIndent(envelope, "", "  ")
}

func decryptRecords(vault sealedVault, key []byte) ([]storedKeyRecord, error) {
	gcm, err := vaultCipher(key)
	if err != nil {
		return nil, err
	}
	aad, err := authenticatedData(vault.envelope)
	if err != nil {
		return nil, errVaultCrypto
	}
	// Allocate the output explicitly so even a failed Open has its scratch space cleared.
	buffer := make([]byte, len(vault.ciphertext)-tagSize)
	defer clear(buffer)
	plaintext, err := gcm.Open(buffer[:0], vault.nonce, vault.ciphertext, aad)
	if err != nil {
		return nil, errVaultWrongPassword
	}
	return decodeRecords(plaintext)
}

func decodeRecords(plaintext []byte) ([]storedKeyRecord, error) {
	// encoding/json otherwise replaces malformed UTF-8, silently changing key bytes.
	if !utf8.Valid(plaintext) {
		return nil, invalidVault("invalid_records")
	}
	decoder := json.NewDecoder(bytes.NewReader(plaintext))
	decoder.DisallowUnknownFields()
	token, err := decoder.Token()
	if err != nil || token != json.Delim('[') {
		return nil, invalidVault("invalid_records")
	}
	records := make([]storedKeyRecord, 0)
	success := false
	defer func() {
		if !success {
			clear(records)
		}
	}()
	for decoder.More() {
		if len(records) == maxRecords {
			return nil, invalidVault("too_many_records")
		}
		var record storedKeyRecord
		if err := decoder.Decode(&record); err != nil {
			return nil, invalidVault("invalid_records")
		}
		records = append(records, record)
	}
	if token, err = decoder.Token(); err != nil || token != json.Delim(']') {
		return nil, invalidVault("invalid_records")
	}
	if err := decoder.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return nil, invalidVault("invalid_records")
	}
	if err := validateRecords(records); err != nil {
		return nil, err
	}
	// encoding/json owns independent strings, not views into the soon-cleared bytes.
	// Clearing record structs later releases references but cannot erase Go strings.
	success = true
	return records, nil
}

func validateRecords(records []storedKeyRecord) error {
	if records == nil {
		return invalidVault("invalid_records")
	}
	if len(records) > maxRecords {
		return invalidVault("too_many_records")
	}
	seenIDs := make(map[string]struct{}, len(records))
	for _, record := range records {
		if _, exists := seenIDs[record.ID]; exists {
			return invalidVault("invalid_records")
		}
		seenIDs[record.ID] = struct{}{}
		for _, field := range []string{record.ID, record.Provider, record.Name, record.Value, record.CreatedAt, record.UpdatedAt} {
			if len(field) > maxRecordFieldBytes || !utf8.ValidString(field) || strings.TrimSpace(field) == "" {
				return invalidVault("invalid_records")
			}
		}
	}
	return nil
}
