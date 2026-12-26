package controllerauth

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"slices"
	"strings"
	"time"

	"github.com/kimata1007/gitform/internal/adapter/githubremote"
	"github.com/kimata1007/gitform/internal/config"
)

type PolicyFile string

type Record struct {
	Digest       string    `json:"sha256"`
	ExpiresAt    time.Time `json:"expires_at"`
	Repositories []string  `json:"repositories,omitempty"`
}

func (f PolicyFile) Load() ([]Record, error) {
	data, err := os.ReadFile(string(f))
	if err != nil {
		return nil, fmt.Errorf("read controller auth file: %w", err)
	}
	var records []Record
	if err := json.Unmarshal(data, &records); err != nil || records == nil {
		return nil, errors.New("invalid controller auth file")
	}
	digests := make(map[string]struct{}, len(records))
	for i := range records {
		record := &records[i]
		if !config.ValidControllerToken(record.Digest) || record.ExpiresAt.IsZero() || (record.Repositories != nil && len(record.Repositories) == 0) {
			return nil, errors.New("invalid controller token policy")
		}
		record.Digest = strings.ToLower(record.Digest)
		if _, exists := digests[record.Digest]; exists {
			return nil, errors.New("duplicate controller token digest")
		}
		digests[record.Digest] = struct{}{}
		for i, repo := range record.Repositories {
			normalized, err := repositoryName(repo)
			if err != nil {
				return nil, err
			}
			record.Repositories[i] = normalized
		}
	}
	return records, nil
}

func repositoryName(repo string) (string, error) {
	owner, name, _, err := githubremote.Parse("https://github.com/" + repo)
	if err != nil || !strings.EqualFold(repo, owner+"/"+name) {
		return "", errors.New("controller token repositories must use GitHub owner/repo")
	}
	return strings.ToLower(repo), nil
}

func digestToken(token string) string {
	digest := sha256.Sum256([]byte(token))
	return hex.EncodeToString(digest[:])
}

func (f PolicyFile) Authenticate(token string) (Record, error) {
	invalid := errors.New("invalid controller credential")
	if !config.ValidControllerToken(token) {
		return Record{}, invalid
	}
	records, err := f.Load()
	if err != nil {
		return Record{}, err
	}
	digest := digestToken(token)
	now := time.Now()
	for _, record := range records {
		if record.Digest == digest && now.Before(record.ExpiresAt) {
			return record, nil
		}
	}
	return Record{}, invalid
}

func (t Record) Allows(remote string) bool {
	owner, repo, _, err := githubremote.Parse(remote)
	return err == nil && (t.Repositories == nil || slices.Contains(t.Repositories, strings.ToLower(owner+"/"+repo)))
}
