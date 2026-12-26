package controllerauth

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"golang.org/x/sys/unix"
)

func (f PolicyFile) Issue(output string, repositories []string, ttl time.Duration) (time.Time, error) {
	if ttl <= 0 || len(repositories) == 0 {
		return time.Time{}, errors.New("a positive TTL and at least one repository are required")
	}
	allowed := make([]string, 0, len(repositories))
	for _, repo := range repositories {
		normalized, err := repositoryName(repo)
		if err != nil {
			return time.Time{}, err
		}
		allowed = append(allowed, normalized)
	}
	policyPath, err := canonicalFile(string(f))
	if err != nil {
		return time.Time{}, fmt.Errorf("resolve controller auth file: %w", err)
	}
	output, err = canonicalFile(output)
	if err != nil {
		return time.Time{}, fmt.Errorf("resolve token output file: %w", err)
	}
	if output == policyPath {
		return time.Time{}, errors.New("token output and controller auth file must differ")
	}

	dir, err := os.Open(filepath.Dir(policyPath))
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return time.Time{}, fmt.Errorf("lock controller auth directory: %w", err)
	}
	records, err := loadForIssue(policyPath)
	if err != nil {
		return time.Time{}, err
	}

	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return time.Time{}, err
	}
	token := hex.EncodeToString(random[:])
	expires := time.Now().UTC().Add(ttl)
	records = append(records, Record{Digest: digestToken(token), ExpiresAt: expires, Repositories: allowed})
	policy, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return time.Time{}, err
	}

	policyTemp, err := stageFile(policyPath, append(policy, '\n'))
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = os.Remove(policyTemp) }()
	tokenTemp, err := stageFile(output, []byte(token+"\n"))
	if err != nil {
		return time.Time{}, err
	}
	defer func() { _ = os.Remove(tokenTemp) }()

	if err := os.Link(tokenTemp, output); err != nil {
		return time.Time{}, fmt.Errorf("create token output: %w", err)
	}
	if err := os.Rename(policyTemp, policyPath); err != nil {
		return time.Time{}, errors.Join(fmt.Errorf("replace controller auth file: %w", err), os.Remove(output))
	}
	return expires, nil
}

func loadForIssue(path string) ([]Record, error) {
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, errors.New("controller auth file must be a regular file")
	}
	return PolicyFile(path).Load()
}

func canonicalFile(path string) (string, error) {
	if path == "" {
		return "", errors.New("file path is required")
	}
	dir, err := filepath.Abs(filepath.Dir(path))
	if err != nil {
		return "", err
	}
	dir, err = filepath.EvalSymlinks(dir)
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, filepath.Base(path)), nil
}

func stageFile(destination string, data []byte) (string, error) {
	file, err := os.CreateTemp(filepath.Dir(destination), ".gitform-token-*")
	if err != nil {
		return "", err
	}
	_, writeErr := file.Write(data)
	err = errors.Join(writeErr, file.Sync(), file.Close())
	if err != nil {
		return "", errors.Join(err, os.Remove(file.Name()))
	}
	return file.Name(), nil
}
