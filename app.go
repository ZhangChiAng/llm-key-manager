package main

import (
	"context"

	"llm-key-manager/internal/keystore"
	"llm-key-manager/internal/probe"

	"github.com/wailsapp/wails/v2/pkg/runtime"
)

// App manages backend state and exposes methods to the Wails frontend.
type App struct {
	ctx    context.Context
	cancel context.CancelFunc
	store  *keystore.Store
}

// VaultStatus exposes only the local vault state, path, and a non-secret reason code.
type VaultStatus struct {
	State    string `json:"state"`
	FilePath string `json:"filePath"`
	Reason   string `json:"reason,omitempty"`
}

// KeyRecord describes API key metadata returned to the frontend.
type KeyRecord struct {
	// ID is a generated unique identifier based on the creation timestamp.
	ID string `json:"id"`
	// Provider names the API provider this key belongs to.
	Provider string `json:"provider"`
	// Name is the user-facing label for the key.
	Name string `json:"name"`
	// MaskedValue contains the redacted API key content for display.
	MaskedValue string `json:"maskedValue"`
	// CreatedAt records when the key was saved in RFC3339 format.
	CreatedAt string `json:"createdAt"`
	// UpdatedAt records when the key metadata or encrypted value last changed in RFC3339 format.
	UpdatedAt string `json:"updatedAt"`
}

// KeyProbeResult contains only a safe, transient conclusion.
// Available means the preset model generated a response at the time of the probe.
type KeyProbeResult struct {
	Status string `json:"status"`
}

// NewApp creates a new App application struct
func NewApp() *App {
	return &App{ctx: context.Background(), store: &keystore.Store{}}
}

// startup is called when the app starts. The context is saved
// so we can call the runtime methods
func (a *App) startup(ctx context.Context) {
	a.ctx, a.cancel = context.WithCancel(ctx)
}

// shutdown cancels probes/unlock backoff and releases the derived vault key.
func (a *App) shutdown(_ context.Context) {
	if a.cancel != nil {
		a.cancel()
	}
	a.store.Close()
}

// GetVaultStatus inspects the local vault without requesting a password.
func (a *App) GetVaultStatus() (VaultStatus, error) {
	status, err := a.store.Status()
	return VaultStatus{State: status.State, FilePath: status.FilePath, Reason: status.Reason}, err
}

// SetupVault creates and unlocks a new vault; existing files are never overwritten.
func (a *App) SetupVault(password string) error {
	if err := a.ctx.Err(); err != nil {
		return err
	}
	return a.store.Setup(password)
}

// UnlockVault opens a locked vault without exposing decrypted data to the UI.
// An unlocked session with an unchanged file succeeds without reauthenticating the password.
func (a *App) UnlockVault(password string) error {
	return a.store.Unlock(a.ctx, password)
}

// ExportVault saves encrypted bytes through a native dialog. Cancellation returns false, nil.
// Selecting the active vault or a same-file alias returns an error, not export success.
func (a *App) ExportVault() (bool, error) {
	status, err := a.store.Status()
	if err != nil {
		return false, err
	}
	if status.State != keystore.StateUnlocked {
		return false, keystore.ErrVaultLocked
	}
	path, err := runtime.SaveFileDialog(a.ctx, runtime.SaveDialogOptions{
		Title: "Export encrypted vault", DefaultFilename: "keys.json",
		Filters:              []runtime.FileFilter{{DisplayName: "JSON vault (*.json)", Pattern: "*.json"}},
		CanCreateDirectories: true,
	})
	if err != nil || path == "" {
		return false, err
	}
	if err := a.ctx.Err(); err != nil {
		return false, err
	}
	// The Store rechecks the session and file after the user has closed the dialog.
	if err := a.store.ExportTo(path); err != nil {
		return false, err
	}
	return true, nil
}

// ImportVault copies a portable encrypted vault without asking for its password.
// It is only available before initialization and leaves the imported file locked.
func (a *App) ImportVault() (bool, error) {
	status, err := a.store.Status()
	if err != nil {
		return false, err
	}
	if status.State != keystore.StateUninitialized {
		return false, keystore.ErrVaultExists
	}
	path, err := runtime.OpenFileDialog(a.ctx, runtime.OpenDialogOptions{
		Title: "Import encrypted vault", DefaultFilename: "keys.json",
		Filters: []runtime.FileFilter{{DisplayName: "JSON vault (*.json)", Pattern: "*.json"}},
	})
	if err != nil || path == "" {
		return false, err
	}
	if err := a.ctx.Err(); err != nil {
		return false, err
	}
	// Revalidate initialization after the dialog; another request may have set it up.
	if err := a.store.ImportFrom(path); err != nil {
		return false, err
	}
	return true, nil
}

// SaveKey stores an encrypted API key after the frontend validates required fields.
func (a *App) SaveKey(provider string, name string, value string) error {
	return a.store.Add(provider, name, value)
}

// ListKeys returns all locally saved API keys with masked values only.
func (a *App) ListKeys() ([]KeyRecord, error) {
	storedRecords, err := a.store.List()
	if err != nil {
		return nil, err
	}

	records := make([]KeyRecord, 0, len(storedRecords))
	for _, record := range storedRecords {
		value, err := record.Masked()
		if err != nil {
			return nil, err
		}

		records = append(records, KeyRecord{
			ID:          record.ID,
			Provider:    record.Provider,
			Name:        record.Name,
			MaskedValue: value,
			CreatedAt:   record.CreatedAt,
			UpdatedAt:   record.UpdatedAt,
		})
	}

	return records, nil
}

// UpdateKey updates frontend-validated metadata and optionally replaces the encrypted key value.
// An empty value preserves the existing encrypted key.
func (a *App) UpdateKey(id string, provider string, name string, value string) error {
	return a.store.Update(id, provider, name, value)
}

// CopyKey decrypts the saved API key and writes the plaintext to the clipboard.
func (a *App) CopyKey(id string) error {
	record, err := a.store.Get(id)
	if err != nil {
		return err
	}
	value, err := record.Reveal()
	if err != nil {
		return err
	}
	return runtime.ClipboardSetText(a.ctx, value)
}

// DeleteKey removes all saved API keys matching the provided record ID.
func (a *App) DeleteKey(id string) error {
	return a.store.Delete(id)
}

// ListProviderPresets supplies the fixed provider names used by suggestions and probes.
func (a *App) ListProviderPresets() []string {
	return probe.ProviderNames()
}

// ProbeKey decrypts a saved key only in the backend and makes one billable request.
// It never persists results or returns response bodies, headers, or network errors.
func (a *App) ProbeKey(id string) (KeyProbeResult, error) {
	result := KeyProbeResult{Status: string(probe.Failed)}
	record, err := a.store.Get(id)
	if err != nil {
		return result, err
	}
	// All metadata is now encrypted too. Match it before Reveal so unsupported
	// providers never receive a plaintext key or trigger a network request.
	if !probe.Supports(record.Provider) {
		result.Status = string(probe.Unsupported)
		return result, nil
	}
	value, err := record.Reveal()
	if err != nil {
		return result, err
	}
	result.Status = string(probe.Check(a.ctx, record.Provider, value))
	return result, nil
}
