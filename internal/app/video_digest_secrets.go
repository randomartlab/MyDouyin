package app

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/egoist/mygo"

	"douyin/internal/aisub"
)

type digestSecretBackend interface {
	Get(string) ([]byte, error)
	Set(string, []byte) error
	Delete(string) error
}

func (a *app) digestSecretStore() digestSecretBackend {
	if a.digestSecrets != nil {
		return a.digestSecrets
	}
	if testing.Testing() {
		return nil
	}
	if a.settingsFile == "" {
		return nil
	}
	return mygo.Secrets.Service("MyDouyin.VideoDigest." + fmt.Sprintf("%x", sha256.Sum256([]byte(filepath.Clean(a.settingsFile)))))
}

// Keep the legacy auth identifier so saved endpoints require no migration.
func (a *app) digestSecretName(kind, id string, cfg aisub.DigestEndpoint) string {
	if cfg.Auth != "session" || cfg.BaseURL == "" {
		return ""
	}
	identity, _ := json.Marshal([]string{filepath.Clean(a.settingsFile), kind, id, cfg.BaseURL, cfg.Model, cfg.ASRProtocol})
	return fmt.Sprintf("video-digest-%s-%x", kind, sha256.Sum256(identity))
}

var errDigestSecretBusy = errors.New("正在访问系统钥匙串，请稍后重试")

func (a *app) resolveDigestKey(kind, id string, cfg aisub.DigestEndpoint, key string) (string, error) {
	if key == "" {
		if store, name := a.digestSecretStore(), a.digestSecretName(kind, id, cfg); store != nil && name != "" {
			if a.digestSecretBusy {
				return "", errDigestSecretBusy
			}
			a.digestSecretBusy = true
			value, err := store.Get(name)
			a.digestSecretBusy = false
			if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
				return "", errors.New("无法读取系统钥匙串中的视频摘录 API 密钥")
			}
			key = string(value)
		}
	}
	if cfg.Auth == "session" && key == "" {
		if kind == "asr" {
			return "", errors.New("请在「视频摘录模型」的当前语音识别配置中保存 API 密钥")
		}
		return "", errors.New("请在「视频摘录模型」的文本模型配置中保存 API 密钥")
	}
	return aisub.ResolveDigestKey(cfg, key)
}

func (a *app) clearDigestSecret(kind, id string, cfg aisub.DigestEndpoint) error {
	store, name := a.digestSecretStore(), a.digestSecretName(kind, id, cfg)
	if store == nil || name == "" {
		return nil
	}
	if a.digestSecretBusy {
		return errDigestSecretBusy
	}
	a.digestSecretBusy = true
	defer func() { a.digestSecretBusy = false }()
	if err := store.Delete(name); err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
		return errors.New("无法清除系统钥匙串中的视频摘录 API 密钥")
	}
	return nil
}

func (a *app) persistDigestSecrets(store digestSecretBackend, next aisub.DigestModels, asrKeys map[string]string, chatKey string) error {
	if a.digestSecretBusy {
		return errDigestSecretBusy
	}
	a.digestSecretBusy = true
	defer func() { a.digestSecretBusy = false }()

	type change struct {
		name, key string
		previous  []byte
	}
	var changes []change
	active := make(map[string]bool)
	record := func(kind, id string, cfg aisub.DigestEndpoint, key string) {
		if name := a.digestSecretName(kind, id, cfg); name != "" {
			active[name] = true
			if key != "" {
				changes = append(changes, change{name: name, key: key})
			}
		}
	}
	for _, profile := range next.ASRProfiles {
		record("asr", profile.ID, profile.Endpoint, asrKeys[profile.ID])
	}
	record("chat", "", next.Chat, chatKey)
	remove := func(kind, id string, cfg aisub.DigestEndpoint) {
		if name := a.digestSecretName(kind, id, cfg); name != "" && !active[name] {
			changes = append(changes, change{name: name})
		}
	}
	for _, profile := range a.digestModels.ASRProfiles {
		remove("asr", profile.ID, profile.Endpoint)
	}
	remove("chat", "", a.digestModels.Chat)

	// Snapshot affected entries before applying a multi-profile change.
	for i := range changes {
		value, err := store.Get(changes[i].name)
		if err != nil && !errors.Is(err, mygo.ErrSecretNotFound) {
			return errors.New("无法读取系统钥匙串中的视频摘录 API 密钥")
		}
		changes[i].previous = value
	}
	for i, item := range changes {
		var err error
		if item.key != "" {
			err = store.Set(item.name, []byte(item.key))
		} else if item.previous != nil {
			err = store.Delete(item.name)
		}
		if err != nil {
			var rollbackErr error
			for j := i - 1; j >= 0; j-- {
				applied := changes[j]
				if applied.previous != nil {
					rollbackErr = errors.Join(rollbackErr, store.Set(applied.name, applied.previous))
				} else if applied.key != "" {
					rollbackErr = errors.Join(rollbackErr, store.Delete(applied.name))
				}
			}
			if rollbackErr != nil {
				return errors.New("钥匙串写入和恢复均失败，请检查系统钥匙串")
			}
			return errors.New("无法保存视频摘录 API 密钥，请检查系统钥匙串")
		}
	}
	return nil
}
