package divert

import (
	"errors"
	"os"
	"path/filepath"
	"testing"
)

// The interface offers to download WinDivert when it is missing, and the user
// then presses start again without restarting Goxifier. That only works if a
// failed load is retried rather than answered from memory.
func TestAFailedLoadIsNotRemembered(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	first := Load()
	if first == nil {
		t.Skip("WinDivert is installed beside the test binary, so there is no failure to retry")
	}
	if !errors.Is(first, ErrDriverUnavailable) {
		t.Fatalf("a missing library reported %v, want it to wrap ErrDriverUnavailable", first)
	}

	// The library appears, as it does the moment the download finishes. This
	// one is not a real DLL, so loading it still fails — but with a different
	// complaint, which can only happen if the second call went and looked
	// again instead of repeating the first answer.
	if err := os.WriteFile(filepath.Join(dir, DLLName), []byte("not a library"), 0o600); err != nil {
		t.Fatal(err)
	}
	second := Load()
	if second == nil {
		t.Fatal("a file that is not a library loaded successfully")
	}
	if second.Error() == first.Error() {
		t.Errorf("the second attempt gave the first answer again (%v), so the failure was cached", first)
	}
	if !errors.Is(second, ErrDriverUnavailable) {
		t.Errorf("the retry reported %v, want it to wrap ErrDriverUnavailable", second)
	}
}

// Whatever went wrong, the caller only has to test for one error to know that
// installing or repairing WinDivert is the answer.
func TestEveryLoadFailureIsADriverFailure(t *testing.T) {
	dir := t.TempDir()
	t.Chdir(dir)

	if err := Load(); err != nil && !errors.Is(err, ErrDriverUnavailable) {
		t.Errorf("missing library: %v does not wrap ErrDriverUnavailable", err)
	}
	if err := os.WriteFile(filepath.Join(dir, DLLName), []byte("MZ but not really"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := Load(); err != nil && !errors.Is(err, ErrDriverUnavailable) {
		t.Errorf("unloadable library: %v does not wrap ErrDriverUnavailable", err)
	}
}
