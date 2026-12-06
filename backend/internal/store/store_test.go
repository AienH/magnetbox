package store

import (
	"context"
	"path/filepath"
	"testing"
	"time"

	"log/slog"
)

func openTest(t *testing.T) *Store {
	t.Helper()
	s, err := Open(filepath.Join(t.TempDir(), "test.db"), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { s.Close() })
	return s
}

func TestTaskRoundTrip(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	task := &Task{ID: "t1", Kind: "bt", Name: "ubuntu", Status: "downloading", URI: "magnet:?xt=urn:btih:abc",
		Selected: "*", RatioLimit: 1.5, CreatedAt: time.Now(), UpdatedAt: time.Now()}
	if err := s.InsertTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	if err := s.ReplaceFiles(ctx, "t1", []File{{TaskID: "t1", Index: 0, Path: "a/1.bin", Size: 10}, {TaskID: "t1", Index: 1, Path: "a/2.bin", Size: 20}}); err != nil {
		t.Fatal(err)
	}
	task.Status = "completed"
	task.Completed = 30
	task.Kind = "http" // kind is mutable (http task promoted to torrent)
	if err := s.SaveTask(ctx, task); err != nil {
		t.Fatal(err)
	}
	got, err := s.GetTask(ctx, "t1")
	if err != nil {
		t.Fatal(err)
	}
	if got.Status != "completed" || got.Completed != 30 || got.Kind != "http" || got.RatioLimit != 1.5 {
		t.Fatalf("unexpected task: %+v", got)
	}
	files, err := s.ListFiles(ctx, "t1")
	if err != nil || len(files) != 2 || files[1].Size != 20 {
		t.Fatalf("unexpected files: %+v (%v)", files, err)
	}
	if err := s.DeleteTask(ctx, "t1"); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetTask(ctx, "t1"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	// cascade removed the file rows
	if files, _ := s.ListFiles(ctx, "t1"); len(files) != 0 {
		t.Fatalf("file rows were not cascaded: %+v", files)
	}
}

func TestSessionsAndSettings(t *testing.T) {
	s := openTest(t)
	ctx := context.Background()
	if err := s.CreateSession(ctx, "h1", "admin", time.Now().Add(time.Hour)); err != nil {
		t.Fatal(err)
	}
	sess, err := s.GetSession(ctx, "h1")
	if err != nil || sess.Username != "admin" {
		t.Fatalf("unexpected session: %+v %v", sess, err)
	}
	if _, err := s.GetSession(ctx, "missing"); err != ErrNotFound {
		t.Fatalf("want ErrNotFound, got %v", err)
	}
	if err := s.SetSetting(ctx, "download_limit", "123"); err != nil {
		t.Fatal(err)
	}
	if v, ok, _ := s.GetSetting(ctx, "download_limit"); !ok || v != "123" {
		t.Fatalf("setting round trip failed: %q %v", v, ok)
	}
	if _, ok, _ := s.GetSetting(ctx, "nope"); ok {
		t.Fatal("missing setting reported as present")
	}
}
