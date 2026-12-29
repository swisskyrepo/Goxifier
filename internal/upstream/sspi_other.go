//go:build !windows

package upstream

import (
	"fmt"

	"goxifier/internal/config"
)

// NTLM and Kerberos are done by Windows, so off Windows there is nothing to do
// them with. Goxifier only runs on Windows; this exists so that the rest of
// the package still builds and can be read by tooling anywhere.
func sspiAuth(pkg string, _ *config.Proxy) (connectAuth, error) {
	return nil, fmt.Errorf("%s authentication needs Windows", pkg)
}
