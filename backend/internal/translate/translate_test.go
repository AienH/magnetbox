package translate

import "testing"

func TestTranslateChinese(t *testing.T) {
	s := New("", "", 0) // built-in dictionary only
	r := s.Translate("欢迎来龙餐馆")
	t.Logf("Original=%q English=%q Source=%q", r.Original, r.English, r.Source)
	if r.Source == "none" {
		t.Errorf("expected translation, got source=none")
	}
	if r.English == "" {
		t.Errorf("expected non-empty English translation")
	}
}

func TestTranslateEnglish(t *testing.T) {
	s := New("", "", 0)
	r := s.Translate("Inception")
	if r.Source != "none" {
		t.Errorf("English query should not be translated, got source=%s", r.Source)
	}
	if r.English != "Inception" {
		t.Errorf("English should pass through unchanged, got %q", r.English)
	}
}

func TestTranslateActor(t *testing.T) {
	s := New("", "", 0)
	r := s.Translate("周星驰")
	t.Logf("Original=%q English=%q Source=%q", r.Original, r.English, r.Source)
	if r.Source == "none" {
		t.Errorf("expected actor name translation, got source=none")
	}
}

func TestContainsChinese(t *testing.T) {
	if !containsChinese("欢迎来龙餐馆") {
		t.Error("containsChinese should return true for Chinese text")
	}
	if containsChinese("Inception") {
		t.Error("containsChinese should return false for English text")
	}
	if containsChinese("FC2-PPV-3087371") {
		t.Error("containsChinese should return false for alphanumeric IDs")
	}
}
