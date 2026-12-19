package app

import (
	"errors"
	"os"
	"strings"
	"sync"
	"testing"

	"douyin/internal/aisub"
	"github.com/egoist/mygo"
)

type fakeDigestSecretStore struct {
	mu      sync.Mutex
	values  map[string][]byte
	failKey string
}

func (s *fakeDigestSecretStore) Get(key string) ([]byte, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if v, ok := s.values[key]; ok {
		return append([]byte(nil), v...), nil
	}
	return nil, mygo.ErrSecretNotFound
}
func (s *fakeDigestSecretStore) Set(key string, v []byte) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if key == s.failKey {
		return errors.New("keychain locked")
	}
	s.values[key] = append([]byte(nil), v...)
	return nil
}
func (s *fakeDigestSecretStore) Delete(key string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	delete(s.values, key)
	return nil
}

func TestDigestAPIKeysPersistOutsideSettingsAndFollowProfile(t *testing.T) {
	store := &fakeDigestSecretStore{values: map[string][]byte{}}
	a := settingsApp(t, "{}")
	a.digestSecrets = store
	models := aisub.DigestModels{ASRProfileID: "asr-a", ASRProfiles: []aisub.DigestASRProfile{{ID: "asr-a", Endpoint: aisub.DigestEndpoint{BaseURL: "https://asr.example/v1", Model: "speech-a", Auth: "session"}}}, Chat: aisub.DigestEndpoint{BaseURL: "https://chat.example/v1", Model: "text-a", Auth: "session"}}
	if err := a.saveDigestModels(models, map[string]string{"asr-a": "asr-secret"}, "chat-secret"); err != nil {
		t.Fatal(err)
	}
	if len(store.values) != 2 {
		t.Fatalf("stored credentials: %d", len(store.values))
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(a.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), "asr-secret") || strings.Contains(string(raw), "chat-secret") {
		t.Fatal("settings contain a credential")
	}
	restart := withRoots(&app{pages: []*page{stub("推荐", 1)}, digestSecrets: store})
	restart.loadSettings(a.settingsFile)
	_, asr, err := restart.digestASRConfig()
	if err != nil || asr != "asr-secret" {
		t.Fatalf("ASR key: %q %v", asr, err)
	}
	_, chat, err := restart.digestChatConfig()
	if err != nil || chat != "chat-secret" {
		t.Fatalf("Chat key: %q %v", chat, err)
	}
	store.failKey = a.digestSecretName("chat", "", models.Chat.Normalized("chat"))
	if err := a.saveDigestModels(models, map[string]string{"asr-a": "replacement"}, "replacement"); err == nil {
		t.Fatal("accepted a failed credential write")
	}
	if _, asr, err := restart.digestASRConfig(); err != nil || asr != "asr-secret" {
		t.Fatal("failed save replaced the previous ASR key", err)
	}
	changed := models
	changed.ASRProfiles = append([]aisub.DigestASRProfile(nil), models.ASRProfiles...)
	changed.ASRProfiles[0].Endpoint.Model = "speech-b"
	if err := a.saveDigestModels(changed, nil, ""); err != nil {
		t.Fatal(err)
	}
	if key, err := a.resolveDigestKey("asr", "asr-a", changed.ASRProfiles[0].Endpoint.Normalized("asr"), ""); err == nil || key != "" {
		t.Fatal("changed model reused old key")
	}
	if len(store.values) != 1 {
		t.Fatalf("obsolete key count %d", len(store.values))
	}
}
