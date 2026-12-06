package cmd

import (
	"testing"

	"github.com/zhongtait/gh-account/internal/config"
)

func TestLoadedCredentialKeysNormalizesIdentity(t *testing.T) {
	auth := config.AuthFile{Credentials: map[string]config.Credential{
		"github.com|alice": {Hostname: "HTTPS://GitHub.com///", Login: "Alice", AccessToken: "token"},
		"github.com|empty": {Hostname: "github.com", Login: "empty"},
	}}

	keys := loadedCredentialKeys(auth)
	if _, found := keys[credentialIdentityKey("alice", "github.com")]; !found {
		t.Fatal("normalized credential was not indexed")
	}
	if _, found := keys[credentialIdentityKey("empty", "github.com")]; found {
		t.Fatal("credential without an access token was indexed")
	}
}
