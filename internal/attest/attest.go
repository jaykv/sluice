// Package attest is proof that a commit went through blinded review.
//
// The orchestrator signs what the reviewers approved: this tree, on this parent, with these
// trailers. The queue refuses anything else, so an agent that pushes straight to submit/ gets
// nowhere, and neither does one that edits an approved commit.
package attest

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"os"
	"strings"
)

const (
	// KeyName is the environment variable that holds the signing key.
	KeyName = "SLUICE_ATTEST_KEY"
	// Seal is the trailer that holds the signature.
	Seal = "Sluice-Attest"
)

// Signed are the trailers the signature covers.
var Signed = []string{"Sluice-Task", "Sluice-Project", "Sluice-Priority", "Sluice-Rounds"}

func Key() ([]byte, error) {
	value := strings.TrimSpace(os.Getenv(KeyName))
	if len(value) < 32 {
		return nil, fmt.Errorf("%s is not set. Make one with `sluice keygen`", KeyName)
	}
	return []byte(value), nil
}

func NewKey() string {
	key := make([]byte, 32)
	rand.Read(key)
	return hex.EncodeToString(key)
}

func Sign(secret []byte, tree, parent string, trailers map[string]string) string {
	parts := []string{tree, parent}
	for _, name := range Signed {
		parts = append(parts, trailers[name])
	}
	payload, err := json.Marshal(parts) // a list, so no two different sets of parts look alike
	if err != nil {
		panic(err) // strings always marshal
	}
	mac := hmac.New(sha256.New, secret)
	mac.Write(payload)
	return hex.EncodeToString(mac.Sum(nil))
}

func Verify(secret []byte, tree, parent string, trailers map[string]string) bool {
	for _, name := range append([]string{Seal}, Signed...) {
		if _, ok := trailers[name]; !ok {
			return false
		}
	}
	return hmac.Equal([]byte(Sign(secret, tree, parent, trailers)), []byte(trailers[Seal]))
}
