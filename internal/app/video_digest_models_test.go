package app

import (
	"os"
	"strings"
	"testing"
	"time"

	"douyin/internal/aisub"
)

func TestDigestModelSettingsPersistence(t *testing.T) {
	a := settingsApp(t, `{"aiSub":{"baseUrl":"https://live.example/v1","model":"live"},"digestModels":{"targetLanguage":" zh-CN ","asr":{"auth":" none "}}}`)
	if a.current().DigestModels != nil || !(settings{}).equal(settings{DigestModels: &aisub.DigestModels{}}) {
		t.Fatal("default digest settings should be omitted and compare equal to absent settings")
	}
	models := aisub.DigestModels{
		ASRProfileID: "cloud-asr",
		ASRProfiles: []aisub.DigestASRProfile{{ID: "cloud-asr", Name: "Cloud", Endpoint: aisub.DigestEndpoint{
			BaseURL: " https://digest-asr.example/v1/ ", Model: " speech ", Auth: "session",
			ASRFormat: "text", Language: "en", MinBilledSeconds: 10, BillingIncrementMs: 1000, ASRRateMicrosPerHour: 50000, Currency: "CAD",
		}}},
		Chat: aisub.DigestEndpoint{
			BaseURL: "http://127.0.0.1:11434/v1", Model: "text", Auth: "session",
			ChatInputRateMicrosPerMillionTokens: 100000, ChatOutputRateMicrosPerMillionTokens: 200000, Currency: "USD",
			ChatLimitField: "max_completion_tokens", ChatInputBytes: 12000,
		},
		TargetLanguage: "zh-TW",
	}
	if err := a.saveDigestModels(models, map[string]string{"cloud-asr": "asr-only-test-key"}, "chat-only-test-key"); err != nil {
		t.Fatal(err)
	}
	if err := a.flushSettings(); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(a.settingsFile)
	if err != nil {
		t.Fatal(err)
	}
	for _, key := range []string{"asr-only-test-key", "chat-only-test-key"} {
		if strings.Contains(string(raw), key) {
			t.Fatal("settings file contains a digest session key")
		}
	}
	restart := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	restart.loadSettings(a.settingsFile)
	got := restart.current()
	if got.DigestModels == nil || !got.DigestModels.Equal(models.Normalized()) {
		t.Fatalf("digest settings after restart: %+v", got.DigestModels)
	}
	if restart.digestASRSessionKeys["cloud-asr"] != "" || restart.digestChatSessionKey != "" {
		t.Fatal("digest session key restored from disk")
	}
	if got.AISub == nil || got.AISub.BaseURL != "https://live.example/v1" || got.AISub.Model != "live" {
		t.Fatal("saving digest models changed live subtitles")
	}
	nonCanonical := got
	nonCanonical.DigestModels = &models
	if !got.equal(nonCanonical) {
		t.Fatal("normalized digest models should compare equal")
	}
	models.Chat.ChatOutputRateMicrosPerMillionTokens++
	if got.equal(nonCanonical) {
		t.Fatal("different Chat rate must mark settings changed")
	}
}

func TestDigestModelBackupKeepsLocal(t *testing.T) {
	a := settingsApp(t, `{"volume":0.3,"digestModels":{"asr":{"baseUrl":"https://local-asr.example/v1","model":"speech","auth":"session"},"chat":{"baseUrl":"https://local-chat.example/v1","model":"text","auth":"env","keyEnv":"SITE_CHAT_KEY"}}}`)
	a.digestASRSessionKeys = map[string]string{"legacy-asr": "local-test-session-key"}
	local := a.digestModels
	data, err := a.settingsBackupJSON(time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	for _, term := range []string{"digestModels", "local-asr.example", "local-chat.example", "SITE_CHAT_KEY", "local-test-session-key"} {
		if strings.Contains(string(data), term) {
			t.Fatalf("portable backup includes local marker %q", term)
		}
	}
	const incoming = `{"format":"mydouyin-settings","version":1,"settings":{"volume":0.7,"digestModels":{"asr":{"baseUrl":"https://import-asr.example/v1","model":"foreign","auth":"env","keyEnv":"IMPORTED_ASR_KEY"},"targetLanguage":"en"}}}`
	if _, err := a.restoreSettings([]byte(incoming)); err != nil {
		t.Fatal(err)
	}
	if a.volume != 0.7 || !a.digestModels.Equal(local) || a.digestASRSessionKeys["legacy-asr"] != "local-test-session-key" {
		t.Fatal("restore did not apply portable settings while preserving local digest config and key")
	}
	restart := withRoots(&app{pages: []*page{stub("推荐", 1)}})
	restart.loadSettings(a.settingsFile)
	if !restart.digestModels.Equal(local) || restart.digestASRSessionKeys["legacy-asr"] != "" {
		t.Fatal("restored file did not preserve just the local non-secret digest config")
	}
	empty := settingsApp(t, `{}`)
	if _, err := empty.restoreSettings([]byte(incoming)); err != nil {
		t.Fatal(err)
	}
	if empty.current().DigestModels != nil {
		t.Fatal("restore imported digest settings onto an unconfigured machine")
	}
}

func TestDigestModelSaveIsAtomicAndIsolatesSessionKeys(t *testing.T) {
	var a app
	models := aisub.DigestModels{
		ASRProfileID: "asr-one",
		ASRProfiles:  []aisub.DigestASRProfile{{ID: "asr-one", Name: "one", Endpoint: aisub.DigestEndpoint{BaseURL: "https://asr.example/v1", Model: "speech", Auth: "session"}}},
		Chat:         aisub.DigestEndpoint{BaseURL: "https://chat.example/v1", Model: "text", Auth: "session"},
	}
	if err := a.saveDigestModels(models, map[string]string{"asr-one": "first-asr"}, "first-chat"); err != nil {
		t.Fatal(err)
	}
	models.ASRProfiles[0].Endpoint.Model = "new-speech"
	invalid := models
	invalid.Chat.BaseURL = "http://chat.example/v1"
	if err := a.saveDigestModels(invalid, map[string]string{"asr-one": "new-asr"}, ""); err == nil {
		t.Fatal("saved invalid Chat endpoint")
	}
	if a.digestModels.ASRProfiles[0].Endpoint.Model != "speech" || a.digestASRSessionKeys["asr-one"] != "first-asr" || a.digestChatSessionKey != "first-chat" {
		t.Fatal("invalid save changed a model or key")
	}
	if err := a.saveDigestModels(models, nil, ""); err != nil {
		t.Fatal(err)
	}
	if a.digestASRSessionKeys["asr-one"] != "" || a.digestChatSessionKey != "first-chat" {
		t.Fatal("changing the ASR model should clear only its own key")
	}
	models.Chat.BaseURL = "https://new-chat.example/v1"
	if err := a.saveDigestModels(models, nil, "new-chat"); err != nil {
		t.Fatal(err)
	}
	if a.digestChatSessionKey != "new-chat" {
		t.Fatal("endpoint change lost the key entered in the same save")
	}
	models.Chat.Auth = "env"
	models.Chat.KeyEnv = "DIGEST_TEST_UNRESOLVED_ENV"
	models.ASRProfiles = nil
	models.ASRProfileID = ""
	if err := a.saveDigestModels(models, nil, ""); err != nil {
		t.Fatal(err)
	}
	if a.digestChatSessionKey != "" || a.digestModels.Chat.KeyEnv != models.Chat.KeyEnv || len(a.digestModels.ASRProfiles) != 0 {
		t.Fatal("switching away from session auth reused a key or failed to allow an empty ASR endpoint")
	}
}
