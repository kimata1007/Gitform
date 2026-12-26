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

const tokenLifetime = 30 * 24 * time.Hour

func (f PolicyFile) Issue() (string, time.Time, error) {
	policyPath, err := filepath.Abs(string(f))
	if err != nil || f == "" {
		return "", time.Time{}, errors.New("valid controller auth file path is required")
	}
	if err := os.MkdirAll(filepath.Dir(policyPath), 0o700); err != nil {
		return "", time.Time{}, err
	}

	dir, err := os.Open(filepath.Dir(policyPath))
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = dir.Close() }()
	if err := unix.Flock(int(dir.Fd()), unix.LOCK_EX|unix.LOCK_NB); err != nil {
		return "", time.Time{}, fmt.Errorf("lock controller auth directory: %w", err)
	}
	records, err := loadForIssue(policyPath)
	if err != nil {
		return "", time.Time{}, err
	}

	var random [32]byte
	if _, err := rand.Read(random[:]); err != nil {
		return "", time.Time{}, err
	}
	token := hex.EncodeToString(random[:])
	digest := digestToken(token)
	output := filepath.Join(filepath.Dir(policyPath), "agent-"+digest[:16]+".token")
	expires := time.Now().UTC().Add(tokenLifetime)
	records = append(records, Record{Digest: digest, ExpiresAt: expires})
	policy, err := json.MarshalIndent(records, "", "  ")
	if err != nil {
		return "", time.Time{}, err
	}

	policyTemp, err := stageFile(policyPath, append(policy, '\n'))
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = os.Remove(policyTemp) }()
	tokenTemp, err := stageFile(output, []byte(token+"\n"))
	if err != nil {
		return "", time.Time{}, err
	}
	defer func() { _ = os.Remove(tokenTemp) }()

	if err := os.Link(tokenTemp, output); err != nil {
		return "", time.Time{}, fmt.Errorf("create token output: %w", err)
	}
	if err := os.Rename(policyTemp, policyPath); err != nil {
		return "", time.Time{}, errors.Join(fmt.Errorf("replace controller auth file: %w", err), os.Remove(output))
	}
	return output, expires, nil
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
