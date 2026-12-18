package config

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

type GitHubAppConfig struct {
	AppID, InstallationID int64
	PrivateKeyFile        string
}

func GitHubApp() (GitHubAppConfig, error) {
	appID, err := positiveID("GITFORM_GITHUB_APP_ID")
	if err != nil {
		return GitHubAppConfig{}, err
	}
	installationID, err := positiveID("GITFORM_GITHUB_APP_INSTALLATION_ID")
	if err != nil {
		return GitHubAppConfig{}, err
	}
	keyFile := os.Getenv("GITFORM_GITHUB_APP_PRIVATE_KEY_FILE")
	if strings.TrimSpace(keyFile) == "" {
		return GitHubAppConfig{}, errors.New("GITFORM_GITHUB_APP_PRIVATE_KEY_FILE is required")
	}
	return GitHubAppConfig{AppID: appID, InstallationID: installationID, PrivateKeyFile: keyFile}, nil
}

func positiveID(key string) (int64, error) {
	id, err := strconv.ParseInt(os.Getenv(key), 10, 64)
	if err != nil || id <= 0 {
		return 0, fmt.Errorf("%s must be a positive integer", key)
	}
	return id, nil
}
