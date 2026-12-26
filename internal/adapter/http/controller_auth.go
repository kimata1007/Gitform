package http

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	"github.com/kimata1007/gitform/internal/config"
)

type tokenFile string

type agentToken struct {
	Digest       string    `json:"sha256"`
	ExpiresAt    time.Time `json:"expires_at"`
	Repositories []string  `json:"repositories"`
}

func (f tokenFile) load() (map[string]agentToken, error) {
	data, err := os.ReadFile(string(f))
	if err != nil {
		return nil, errors.New("cannot read controller auth file")
	}
	var records []agentToken
	if err := json.Unmarshal(data, &records); err != nil || records == nil {
		return nil, errors.New("invalid controller auth file")
	}
	tokens := make(map[string]agentToken, len(records))
	for _, record := range records {
		if !config.ValidControllerToken(record.Digest) || record.ExpiresAt.IsZero() || len(record.Repositories) == 0 {
			return nil, errors.New("invalid controller token policy")
		}
		digest := strings.ToLower(record.Digest)
		if _, exists := tokens[digest]; exists {
			return nil, errors.New("duplicate controller token digest")
		}
		for i, repo := range record.Repositories {
			owner, name, _, err := githubremote.Parse("https://github.com/" + repo)
			if err != nil || !strings.EqualFold(repo, owner+"/"+name) {
				return nil, errors.New("invalid repository in controller token policy")
			}
			record.Repositories[i] = strings.ToLower(repo)
		}
		tokens[digest] = record
	}
	return tokens, nil
}

func (f tokenFile) authenticate(req *http.Request) (agentToken, error) {
	invalid := errors.New("invalid controller credential")
	token := config.BearerToken(req.Header.Values("Authorization"))
	if token == "" {
		return agentToken{}, invalid
	}
	tokens, err := f.load()
	if err != nil {
		return agentToken{}, err
	}
	digest := sha256.Sum256([]byte(token))
	record, found := tokens[hex.EncodeToString(digest[:])]
	if !found || !time.Now().Before(record.ExpiresAt) {
		return agentToken{}, invalid
	}
	return record, nil
}

func (t agentToken) allows(remote string) bool {
	owner, repo, _, err := githubremote.Parse(remote)
	return err == nil && slices.Contains(t.Repositories, strings.ToLower(owner+"/"+repo))
}
