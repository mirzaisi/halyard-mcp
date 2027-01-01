package setup

import (
	"crypto/rand"
	"encoding/hex"

	"github.com/zalando/go-keyring"

	"halyard/internal/ipc"
	"halyard/internal/paths"
)

// doctorService is the keychain service the probe writes its throwaway
// item under; it never touches the store's own key.
const doctorService = "halyard-doctor"

// DefaultProbes returns the real probes for the running system. Calling
// them touches the real keychain (a throwaway item), the registry and the
// daemon's pipe, so tests never use them. None of them opens a prompt.
func DefaultProbes(p paths.Paths) Probes {
	return Probes{
		Keychain: func() error {
			b := make([]byte, 16)
			if _, err := rand.Read(b); err != nil {
				return err
			}
			v := hex.EncodeToString(b)
			if err := keyring.Set(doctorService, "probe", v); err != nil {
				return err
			}
			got, err := keyring.Get(doctorService, "probe")
			_ = keyring.Delete(doctorService, "probe")
			if err != nil {
				return err
			}
			if got != v {
				return errProbeMismatch
			}
			return nil
		},
		Webview: webviewVersion,
		Daemon: func() (bool, error) {
			c, err := ipc.Dial(p.Pipe)
			if err != nil {
				return false, nil
			}
			c.Close()
			return true, nil
		},
		FreeBytes: freeBytes,
	}
}

type probeError string

func (e probeError) Error() string { return string(e) }

const (
	errProbeMismatch = probeError("keychain returned a different value")
)
