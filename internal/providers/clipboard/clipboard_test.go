package main

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

func TestActivateRemoveDoesNotDeadlock(t *testing.T) {
	const identifier = "item"

	oldConfig := config
	oldFile := file
	oldHistory := clipboardhistory
	oldModes := availableModes
	oldMode := currentMode
	t.Cleanup(func() {
		config = oldConfig
		file = oldFile
		clipboardhistory = oldHistory
		availableModes = oldModes
		currentMode = oldMode
	})

	config = &Config{MaxItems: 100}
	file = filepath.Join(t.TempDir(), "clipboard.gob")
	clipboardhistory = map[string]*Item{
		identifier: {
			Content: "delete me",
			Time:    time.Now(),
		},
	}
	availableModes = []string{ActionCombined, ActionTextOnly}
	currentMode = ActionCombined

	done := make(chan struct{})
	go func() {
		Activate(false, identifier, ActionRemove, "", "", 0, nil)
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("removing a clipboard item deadlocked")
	}

	if _, ok := clipboardhistory[identifier]; ok {
		t.Fatal("clipboard item was not removed")
	}
}

func setupUpdateTextTest(t *testing.T) {
	t.Helper()

	oldConfig := config
	oldHistory := clipboardhistory
	oldImgTypes := imgTypes
	oldSymbols := symbols
	oldModes := availableModes
	t.Cleanup(func() {
		config = oldConfig
		clipboardhistory = oldHistory
		imgTypes = oldImgTypes
		symbols = oldSymbols
		availableModes = oldModes
	})

	config = &Config{MaxItems: 100}
	clipboardhistory = make(map[string]*Item)
	imgTypes = map[string]string{
		"image/png":  "png",
		"image/jpg":  "jpg",
		"image/jpeg": "jpeg",
		"image/webm": "webm",
	}
	symbols = make(map[string]struct{})
	availableModes = []string{ActionCombined}
}

func setupFakeWlPaste(t *testing.T, mimetypes string) {
	t.Helper()

	binDir := t.TempDir()
	scriptPath := filepath.Join(binDir, "wl-paste")
	script := "#!/bin/sh\nif [ \"$1\" = \"--list-types\" ]; then\n  printf '%s' '" + mimetypes + "'\n  exit 0\nfi\nexit 1\n"
	if err := os.WriteFile(scriptPath, []byte(script), 0o755); err != nil {
		t.Fatalf("failed to write fake wl-paste: %v", err)
	}

	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))
}

func TestUpdateText(t *testing.T) {
	tests := []struct {
		name          string
		text          string
		mimetypes     string
		wantHandled   bool
		wantItemCount int
	}{
		{
			name:          "empty text yields to image",
			text:          "",
			mimetypes:     "text/ico\nimage/png\n",
			wantHandled:   false,
			wantItemCount: 0,
		},
		{
			name:          "whitespace-only text yields to image",
			text:          "  \n\t ",
			mimetypes:     "text/plain\n",
			wantHandled:   false,
			wantItemCount: 0,
		},
		{
			name:          "text/ico with image/png yields to image",
			text:          "\x00\x00\x01\x00binary-ico",
			mimetypes:     "text/ico\nimage/png\n",
			wantHandled:   false,
			wantItemCount: 0,
		},
		{
			name:          "text/_moz_htmlcontext with image/png yields to image",
			text:          "<img src=\"https://example.com/a.png\">",
			mimetypes:     "text/_moz_htmlcontext\nimage/png\n",
			wantHandled:   false,
			wantItemCount: 0,
		},
		{
			name:          "normal text is saved",
			text:          "hello clipboard",
			mimetypes:     "text/plain;charset=utf-8\n",
			wantHandled:   true,
			wantItemCount: 1,
		},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			setupUpdateTextTest(t)
			setupFakeWlPaste(t, tc.mimetypes)

			done := make(chan bool, 1)
			go func() {
				done <- updateText(tc.text)
			}()

			var got bool
			select {
			case got = <-done:
			case <-saveFileChan:
				select {
				case got = <-done:
				case <-time.After(time.Second):
					t.Fatal("updateText did not return after signaling saveFileChan")
				}
			case <-time.After(time.Second):
				t.Fatal("updateText timed out")
			}

			if got != tc.wantHandled {
				t.Fatalf("updateText() = %v, want %v", got, tc.wantHandled)
			}

			if len(clipboardhistory) != tc.wantItemCount {
				t.Fatalf("len(clipboardhistory) = %d, want %d", len(clipboardhistory), tc.wantItemCount)
			}

			if tc.wantItemCount == 1 {
				for _, item := range clipboardhistory {
					if item.Content != tc.text {
						t.Fatalf("saved Content = %q, want %q", item.Content, tc.text)
					}
				}
			}
		})
	}
}
