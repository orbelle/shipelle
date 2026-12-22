package userfile

import (
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strconv"
	"sync"
	"testing"
	"time"
)

func TestConcurrentUpdatesLoseNothing(t *testing.T) {
	path := filepath.Join(t.TempDir(), "dir", "count")
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if err := Update(path, func(old []byte) ([]byte, error) {
				n, _ := strconv.Atoi(string(old))
				return []byte(strconv.Itoa(n + 1)), nil
			}); err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if b, _ := os.ReadFile(path); string(b) != "20" {
		t.Fatalf("count %q", b)
	}
	if entries, _ := os.ReadDir(filepath.Dir(path)); len(entries) != 1 {
		t.Fatalf("left behind %v", entries)
	}
}

func TestRefusedChangeLeavesTheFile(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	refused := errors.New("no")
	if err := Update(path, func([]byte) ([]byte, error) { return nil, refused }); !errors.Is(err, refused) {
		t.Fatal(err)
	}
	if b, _ := os.ReadFile(path); string(b) != "keep" {
		t.Fatalf("file %q", b)
	}
	if err := Update(path, func([]byte) ([]byte, error) { return nil, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("nil did not remove the file: %v", err)
	}
}

func TestStaleLockIsTaken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	old := time.Now().Add(-time.Minute)
	if err := os.Chtimes(path+".lock", old, old); err != nil {
		t.Fatal(err)
	}
	if err := Update(path, func([]byte) ([]byte, error) { return []byte("x"), nil }); err != nil {
		t.Fatal(err)
	}
}

func staleLock(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path+".lock", nil, 0o600); err != nil {
		t.Fatal(err)
	}
	age(t, path+".lock")
}

func age(t *testing.T, path string) {
	t.Helper()
	old := time.Now().Add(-time.Hour)
	if err := os.Chtimes(path, old, old); err != nil {
		t.Error(err)
	}
}

func TestALiveLockIsNeverTaken(t *testing.T) {
	path := filepath.Join(t.TempDir(), "f")
	staleLock(t, path)
	var second sync.WaitGroup
	err := Update(path, func([]byte) ([]byte, error) {
		if runtime.GOOS != "windows" {
			age(t, path+".lock")
		}
		second.Go(func() {
			if err := Update(path, func(old []byte) ([]byte, error) { return append(old, 'b'), nil }); err != nil {
				t.Error(err)
			}
		})
		time.Sleep(10 * lockPoll)
		return []byte("a"), nil
	})
	if err != nil {
		t.Fatal(err)
	}
	second.Wait()
	if b, _ := os.ReadFile(path); string(b) != "ab" {
		t.Fatalf("a change was lost: %q", b)
	}
}

const (
	raceFile   = "USERFILE_TEST_FILE"
	raceStart  = "USERFILE_TEST_START"
	raceRounds = 40
	raceCount  = 6
)

func TestProcessesThatFindTheSameStaleLock(t *testing.T) {
	if dir := os.Getenv(raceFile); dir != "" {
		start, err := strconv.ParseInt(os.Getenv(raceStart), 10, 64)
		if err != nil {
			t.Fatal(err)
		}
		for round := range raceRounds {
			time.Sleep(time.Until(time.UnixMilli(start + int64(round)*20)))
			if err := Update(filepath.Join(dir, strconv.Itoa(round)), func(old []byte) ([]byte, error) {
				time.Sleep(200 * time.Microsecond)
				return append(old, 'x'), nil
			}); err != nil {
				t.Error(err)
			}
		}
		return
	}
	dir := t.TempDir()
	for round := range raceRounds {
		staleLock(t, filepath.Join(dir, strconv.Itoa(round)))
	}
	start := strconv.FormatInt(time.Now().Add(500*time.Millisecond).UnixMilli(), 10)
	var wg sync.WaitGroup
	for range raceCount {
		wg.Go(func() {
			cmd := exec.Command(os.Args[0], "-test.run=^TestProcessesThatFindTheSameStaleLock$")
			cmd.Env = append(os.Environ(), raceFile+"="+dir, raceStart+"="+start)
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Errorf("%v %s", err, out)
			}
		})
	}
	wg.Wait()
	for round := range raceRounds {
		if b, _ := os.ReadFile(filepath.Join(dir, strconv.Itoa(round))); len(b) != raceCount {
			t.Fatalf("round %d kept %d of %d changes", round, len(b), raceCount)
		}
	}
}
