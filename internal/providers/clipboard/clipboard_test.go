package main

import (
	"bytes"
	"encoding/gob"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sync"
	"syscall"
	"testing"
	"time"
)

func drainSaveFileChan() {
	for {
		select {
		case <-saveFileChan:
		default:
			return
		}
	}
}

func TestActivateRemoveDoesNotDeadlock(t *testing.T) {
	const identifier = "item"

	oldConfig := config
	oldFile := file
	oldHistory := clipboardhistory
	oldModes := availableModes
	oldMode := currentMode
	t.Cleanup(func() {
		drainSaveFileChan()
		config = oldConfig
		file = oldFile
		clipboardhistory = oldHistory
		availableModes = oldModes
		currentMode = oldMode
	})

	drainSaveFileChan()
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

	mu.Lock()
	_, exists := clipboardhistory[identifier]
	mu.Unlock()
	if exists {
		t.Fatal("clipboard item was not removed")
	}
}

func setupUpdateTextTest(t *testing.T) {
	t.Helper()

	oldConfig := config
	oldFile := file
	oldHistory := clipboardhistory
	oldImgTypes := imgTypes
	oldSymbols := symbols
	oldModes := availableModes
	oldMode := currentMode
	oldPaused := paused.Load()
	oldClearGen := clearGen.Load()
	oldCmdTimeout := cmdTimeout
	oldOCRTimeout := ocrTimeout
	oldWaitDelay := cmdWaitDelay
	oldSaveDebounce := saveDebounce

	t.Cleanup(func() {
		drainSaveFileChan()
		config = oldConfig
		file = oldFile
		clipboardhistory = oldHistory
		imgTypes = oldImgTypes
		symbols = oldSymbols
		availableModes = oldModes
		currentMode = oldMode
		paused.Store(oldPaused)
		clearGen.Store(oldClearGen)
		cmdTimeout = oldCmdTimeout
		ocrTimeout = oldOCRTimeout
		cmdWaitDelay = oldWaitDelay
		saveDebounce = oldSaveDebounce
	})

	drainSaveFileChan()
	baseDir := t.TempDir()
	cacheDir := filepath.Join(baseDir, "cache")
	tmpDir := filepath.Join(baseDir, "tmp")
	if err := os.MkdirAll(cacheDir, 0o755); err != nil {
		t.Fatalf("failed to create cache dir: %v", err)
	}
	if err := os.MkdirAll(tmpDir, 0o755); err != nil {
		t.Fatalf("failed to create tmp dir: %v", err)
	}
	t.Setenv("XDG_CACHE_HOME", cacheDir)
	t.Setenv("TMPDIR", tmpDir)

	config = &Config{MaxItems: 100, Command: "true"}
	file = filepath.Join(baseDir, "clipboard.gob")
	clipboardhistory = make(map[string]*Item)
	imgTypes = map[string]string{
		"image/png":  "png",
		"image/jpg":  "jpg",
		"image/jpeg": "jpeg",
		"image/webm": "webm",
	}
	symbols = make(map[string]struct{})
	availableModes = []string{ActionCombined}
	currentMode = ActionCombined
	paused.Store(false)
	clearGen.Store(0)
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

func writeFakeTool(t *testing.T, binDir, name, body string) {
	t.Helper()
	p := filepath.Join(binDir, name)
	if err := os.WriteFile(p, []byte("#!/bin/sh\n"+body), 0o755); err != nil {
		t.Fatalf("failed to write fake %s: %v", name, err)
	}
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
			case <-time.After(time.Second):
				t.Fatal("updateText timed out")
			}

			if got != tc.wantHandled {
				t.Fatalf("updateText() = %v, want %v", got, tc.wantHandled)
			}

			mu.Lock()
			defer mu.Unlock()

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

func TestSaveAndIngestContentionPreservesTrailingWrite(t *testing.T) {
	setupUpdateTextTest(t)

	binDir := t.TempDir()
	writeFakeTool(t, binDir, "wl-paste", `if [ "$1" = "--list-types" ]; then
  printf 'text/plain\n'
  exit 0
fi
exit 1
`)
	writeFakeTool(t, binDir, "identify", `printf 'PNG\n'
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	saveDebounce = 2 * time.Millisecond

	stopSave := make(chan struct{})
	saveDone := make(chan struct{})
	go func() {
		defer close(saveDone)
		runSaveToFile(stopSave)
	}()
	t.Cleanup(func() {
		select {
		case <-saveDone:
		default:
			close(stopSave)
			<-saveDone
		}
	})

	contendDone := make(chan struct{})
	go func() {
		var wg sync.WaitGroup
		for worker := range 4 {
			wg.Add(1)
			go func(w int) {
				defer wg.Done()
				for i := range 20 {
					updateText(fmt.Sprintf("worker-%d-item-%d", w, i))
					if i%5 == 0 {
						updateImage([]byte(fmt.Sprintf("img-%d-%d", w, i)))
					}
					_ = Query(nil, "", nil, false, false, 0)
					_ = State(Name)
				}
			}(worker)
		}
		wg.Wait()
		close(contendDone)
	}()

	select {
	case <-contendDone:
	case <-time.After(5 * time.Second):
		t.Fatal("concurrent debounced saves and clipboard updates deadlocked")
	}

	const trailingContent = "final-trailing-clipboard-entry"
	if !updateText(trailingContent) {
		t.Fatal("expected trailing updateText to succeed")
	}

	deadline := time.Now().Add(2 * time.Second)
	for {
		raw, err := os.ReadFile(file)
		if err == nil && len(raw) > 0 {
			var decoded map[string]*Item
			if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&decoded); err == nil {
				found := false
				for _, item := range decoded {
					if item != nil && item.Content == trailingContent {
						found = true
						break
					}
				}
				if found {
					break
				}
			}
		}
		if time.Now().After(deadline) {
			t.Fatalf("trailing entry %q was not persisted to %s", trailingContent, file)
		}
		time.Sleep(5 * time.Millisecond)
	}

	close(stopSave)
	<-saveDone
}

func assertQueryUnblockedWhileBlockedOnFIFO(t *testing.T, startedFIFO, releaseFIFO string, releaseFile *os.File, wantExistingCount int, fn func()) {
	t.Helper()

	fnDone := make(chan struct{})
	go func() {
		defer close(fnDone)
		fn()
	}()

	startedCh := make(chan struct{})
	go func() {
		f, err := os.Open(startedFIFO)
		if err == nil {
			buf := make([]byte, 16)
			_, _ = f.Read(buf)
			_ = f.Close()
		}
		close(startedCh)
	}()

	select {
	case <-startedCh:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for subprocess to reach FIFO barrier")
	}

	queryDone := make(chan int, 1)
	go func() {
		items := Query(nil, "", nil, false, false, 0)
		_ = State(Name)
		queryDone <- len(items)
	}()

	select {
	case count := <-queryDone:
		if count != wantExistingCount {
			t.Fatalf("Query() during in-flight subprocess returned %d items, want %d", count, wantExistingCount)
		}
	case <-time.After(time.Second):
		_, _ = releaseFile.WriteString("go\n")
		t.Fatal("Query() or State() blocked while subprocess was running")
	}

	if _, err := releaseFile.WriteString("go\n"); err != nil {
		t.Fatalf("release subprocess: %v", err)
	}

	select {
	case <-fnDone:
	case <-time.After(2 * time.Second):
		t.Fatal("operation did not complete after subprocess release")
	}
}

func TestQueryIsolationDuringInFlightSubprocesses(t *testing.T) {
	setupUpdateTextTest(t)
	config.OCR = true

	fifoDir := t.TempDir()
	startedFIFO := filepath.Join(fifoDir, "started.fifo")
	releaseFIFO := filepath.Join(fifoDir, "release.fifo")
	if err := syscall.Mkfifo(startedFIFO, 0o600); err != nil {
		t.Fatalf("mkfifo started: %v", err)
	}
	if err := syscall.Mkfifo(releaseFIFO, 0o600); err != nil {
		t.Fatalf("mkfifo release: %v", err)
	}

	releaseFile, err := os.OpenFile(releaseFIFO, os.O_RDWR, 0)
	if err != nil {
		t.Fatalf("open release fifo: %v", err)
	}
	defer releaseFile.Close()

	gateWlPaste := filepath.Join(fifoDir, "gate_wlpaste")
	if err := os.WriteFile(gateWlPaste, []byte("1"), 0o600); err != nil {
		t.Fatalf("write gate file: %v", err)
	}

	binDir := t.TempDir()
	writeFakeTool(t, binDir, "wl-paste", fmt.Sprintf(`if [ "$1" = "--list-types" ]; then
  if [ -f %q ]; then
    printf 'ready\n' > %q
    IFS= read -r _ < %q
  fi
  printf 'text/plain\n'
  exit 0
fi
exit 1
`, gateWlPaste, startedFIFO, releaseFIFO))
	writeFakeTool(t, binDir, "identify", `printf 'PNG\n'
`)
	writeFakeTool(t, binDir, "tesseract", fmt.Sprintf(`printf 'ready\n' > %q
IFS= read -r _ < %q
printf 'extracted ocr text\n'
`, startedFIFO, releaseFIFO))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	clipboardhistory["seed"] = &Item{
		Content: "existing-entry",
		Time:    time.Now(),
		State:   StateEditable,
	}

	assertQueryUnblockedWhileBlockedOnFIFO(t, startedFIFO, releaseFIFO, releaseFile, 1, func() {
		if !updateText("new-entry-behind-slow-wl-paste") {
			t.Error("updateText returned false")
		}
	})

	_ = os.Remove(gateWlPaste)

	assertQueryUnblockedWhileBlockedOnFIFO(t, startedFIFO, releaseFIFO, releaseFile, 2, func() {
		updateImage([]byte("image-behind-slow-ocr"))
	})

	// Clear earlier items and re-seed text-only state so any image file created next
	// belongs exclusively to the in-flight OCR capture.
	Activate(false, "", ActionRemoveAll, "", "", 0, nil)
	mu.Lock()
	clipboardhistory["pre-clear-seed"] = &Item{
		Content: "pre-clear-text",
		Time:    time.Now(),
		State:   StateEditable,
	}
	mu.Unlock()
	drainSaveFileChan()

	clearOCRDone := make(chan struct{})
	go func() {
		defer close(clearOCRDone)
		updateImage([]byte("image-cleared-during-ocr"))
	}()

	ocrStarted := make(chan struct{})
	go func() {
		f, err := os.Open(startedFIFO)
		if err == nil {
			buf := make([]byte, 16)
			_, _ = f.Read(buf)
			_ = f.Close()
		}
		close(ocrStarted)
	}()

	select {
	case <-ocrStarted:
	case <-time.After(2 * time.Second):
		t.Fatal("timed out waiting for tesseract to reach FIFO barrier")
	}

	imgDir := filepath.Join(os.Getenv("XDG_CACHE_HOME"), "elephant", "clipboardimages")
	entriesBeforeClear, err := os.ReadDir(imgDir)
	if err != nil || len(entriesBeforeClear) != 1 {
		t.Fatalf("expected 1 in-flight image file before clear, got %d (err=%v)", len(entriesBeforeClear), err)
	}

	Activate(false, "", ActionRemoveAll, "", "", 0, nil)
	drainSaveFileChan()

	if _, err := releaseFile.WriteString("go\n"); err != nil {
		t.Fatalf("release tesseract after clear: %v", err)
	}

	select {
	case <-clearOCRDone:
	case <-time.After(2 * time.Second):
		t.Fatal("updateImage did not finish after releasing OCR post-clear")
	}

	mu.Lock()
	remainingItems := len(clipboardhistory)
	hasImagesMode := slices.Contains(availableModes, ActionImagesOnly)
	mu.Unlock()

	if remainingItems != 0 || hasImagesMode {
		t.Fatalf("canceled OCR capture published after remove_all (items=%d, hasImagesMode=%v)", remainingItems, hasImagesMode)
	}

	select {
	case <-saveFileChan:
		t.Fatal("canceled OCR capture should not schedule a trailing save")
	default:
	}

	entriesAfterRelease, err := os.ReadDir(imgDir)
	if err != nil || len(entriesAfterRelease) != 0 {
		t.Fatalf("expected canceled OCR capture image file to be removed from disk, got %d files (err=%v)", len(entriesAfterRelease), err)
	}
}

func TestMimeLookupTimeoutSkipsCaptureAndRecovers(t *testing.T) {
	setupUpdateTextTest(t)

	cmdTimeout = 40 * time.Millisecond
	cmdWaitDelay = 20 * time.Millisecond

	stateDir := t.TempDir()
	firstTextMarker := filepath.Join(stateDir, "first_text_read")
	firstMimeMarker := filepath.Join(stateDir, "first_mime_timeout")
	imgFallbackMarker := filepath.Join(stateDir, "unexpected_img_fallback")

	binDir := t.TempDir()
	writeFakeTool(t, binDir, "wl-paste", fmt.Sprintf(`case "$1" in
  --watch)
    printf 'clipboard-changed\nclipboard-changed\n'
    exit 0
    ;;
  -t)
    if [ "$2" = "text" ] && [ ! -f %q ]; then
      : > %q
      printf 'secret-password-or-pem'
      exit 0
    fi
    if [ "$2" = "text" ]; then
      printf 'later-valid-copy'
      exit 0
    fi
    if [ "$2" = "image" ]; then
      : > %q
      printf 'unexpected-image-bytes'
      exit 0
    fi
    exit 1
    ;;
  --list-types)
    if [ ! -f %q ]; then
      : > %q
      sleep 2 &
      sleep 2
      exit 0
    fi
    printf 'text/plain\n'
    exit 0
    ;;
esac
exit 1
`, firstTextMarker, firstTextMarker, imgFallbackMarker, firstMimeMarker, firstMimeMarker))
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	watchDone := make(chan struct{})
	go func() {
		handleChange()
		close(watchDone)
	}()

	select {
	case <-watchDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleChange() wedged on timed-out MIME lookup")
	}

	if _, err := os.Stat(imgFallbackMarker); !os.IsNotExist(err) {
		t.Fatal("MIME lookup failure should skip the event without falling back to image capture")
	}

	mu.Lock()
	defer mu.Unlock()

	if len(clipboardhistory) != 1 {
		t.Fatalf("len(clipboardhistory) = %d, want 1", len(clipboardhistory))
	}
	for _, item := range clipboardhistory {
		if item.Content == "secret-password-or-pem" {
			t.Fatal("secret text was saved despite MIME lookup timeout")
		}
		if item.Content != "later-valid-copy" {
			t.Fatalf("saved Content = %q, want %q", item.Content, "later-valid-copy")
		}
	}
	if !slices.Contains(availableModes, ActionTextOnly) {
		t.Fatal("expected ActionTextOnly after later valid copy")
	}
}

func TestTimeoutRecoveryDuringHungWatcherAndOCRSubprocesses(t *testing.T) {
	setupUpdateTextTest(t)

	cmdTimeout = 40 * time.Millisecond
	ocrTimeout = 40 * time.Millisecond
	cmdWaitDelay = 20 * time.Millisecond
	config.OCR = true

	stateDir := t.TempDir()
	textDoneMarker := filepath.Join(stateDir, "hung_text_attempted")
	imgDoneMarker := filepath.Join(stateDir, "hung_img_attempted")

	binDir := t.TempDir()
	writeFakeTool(t, binDir, "wl-paste", fmt.Sprintf(`case "$1" in
  --watch)
    printf 'clipboard-changed\nclipboard-changed\n'
    exit 0
    ;;
  -t)
    if [ "$2" = "text" ] && [ ! -f %q ]; then
      : > %q
      sleep 2 &
      sleep 2
      exit 0
    fi
    if [ "$2" = "image" ] && [ ! -f %q ]; then
      : > %q
      sleep 2 &
      sleep 2
      exit 0
    fi
    if [ "$2" = "text" ]; then
      printf 'recovered-after-hang'
      exit 0
    fi
    exit 1
    ;;
  --list-types)
    printf 'text/plain\n'
    exit 0
    ;;
esac
exit 1
`, textDoneMarker, textDoneMarker, imgDoneMarker, imgDoneMarker))

	writeFakeTool(t, binDir, "identify", `printf 'PNG\n'
`)
	writeFakeTool(t, binDir, "tesseract", `sleep 2 &
sleep 2
`)
	t.Setenv("PATH", binDir+string(os.PathListSeparator)+os.Getenv("PATH"))

	watchDone := make(chan struct{})
	go func() {
		handleChange()
		close(watchDone)
	}()

	select {
	case <-watchDone:
	case <-time.After(2 * time.Second):
		t.Fatal("handleChange() wedged on hung wl-paste selection owner")
	}

	mu.Lock()
	var foundRecovered bool
	for _, item := range clipboardhistory {
		if item != nil && item.Content == "recovered-after-hang" {
			foundRecovered = true
			break
		}
	}
	hasTextMode := slices.Contains(availableModes, ActionTextOnly)
	mu.Unlock()

	if !foundRecovered {
		t.Fatal("handleChange() did not record subsequent clipboard copy after hung selection timeout")
	}
	if !hasTextMode {
		t.Fatal("expected ActionTextOnly mode after recovered text copy")
	}

	ocrImgDone := make(chan struct{})
	go func() {
		updateImage([]byte("png-payload-with-hung-ocr"))
		close(ocrImgDone)
	}()

	select {
	case <-ocrImgDone:
	case <-time.After(2 * time.Second):
		t.Fatal("updateImage() wedged on hung tesseract OCR subprocess")
	}

	mu.Lock()
	hasImageMode := slices.Contains(availableModes, ActionImagesOnly)
	totalItems := len(clipboardhistory)
	mu.Unlock()

	if !hasImageMode || totalItems != 2 {
		t.Fatalf("expected hung OCR fallback to still save image item (items=%d, hasImageMode=%v)", totalItems, hasImageMode)
	}
}

func TestBoundaryGuardsAndConcurrentAccess(t *testing.T) {
	t.Run("empty history and missing identifier guards", func(t *testing.T) {
		setupUpdateTextTest(t)

		if items := Query(nil, "", nil, false, false, 0); len(items) != 0 {
			t.Fatalf("Query on empty history returned %d items", len(items))
		}
		st := State(Name)
		if st == nil || slices.Contains(st.Actions, ActionRemoveAll) {
			t.Fatalf("unexpected State on empty history: %+v", st)
		}

		trim()
		Activate(false, "", ActionRemoveAll, "", "", 0, nil)
		for _, act := range []string{ActionCopy, ActionEdit, ActionLocalsend, ActionPin, ActionUnpin, ActionRemove} {
			Activate(false, "missing-id", act, "", "", 0, nil)
		}

		mu.Lock()
		pinnedModeAdded := slices.Contains(availableModes, ActionPinnedOnly)
		mu.Unlock()
		if pinnedModeAdded {
			t.Fatal("ActionPin on missing identifier should not add ActionPinnedOnly")
		}

		config.AutoCleanup = 0
		cleanup()
		config.AutoCleanup = -5
		cleanup()
	})

	t.Run("ActionEdit preserves content on read error and updates on success", func(t *testing.T) {
		setupUpdateTextTest(t)

		const id = "editable-id"
		clipboardhistory[id] = &Item{
			Content: "original-text",
			Time:    time.Now(),
			State:   StateEditable,
		}

		config.TextEditorCmd = "rm -f %FILE%"
		Activate(false, id, ActionEdit, "", "", 0, nil)

		mu.Lock()
		gotAfterErr := clipboardhistory[id].Content
		mu.Unlock()
		if gotAfterErr != "original-text" {
			t.Fatalf("ActionEdit overwrote content after read error: got %q, want %q", gotAfterErr, "original-text")
		}

		config.TextEditorCmd = "printf 'updated-text' > %FILE%"
		Activate(false, id, ActionEdit, "", "", 0, nil)

		mu.Lock()
		gotAfterOK := clipboardhistory[id].Content
		mu.Unlock()
		if gotAfterOK != "updated-text" {
			t.Fatalf("ActionEdit content = %q, want %q", gotAfterOK, "updated-text")
		}
	})

	t.Run("ActionEdit does not overwrite removed and recaptured item", func(t *testing.T) {
		setupUpdateTextTest(t)
		setupFakeWlPaste(t, "text/plain\n")

		fifoDir := t.TempDir()
		startedFIFO := filepath.Join(fifoDir, "edit_started.fifo")
		releaseFIFO := filepath.Join(fifoDir, "edit_release.fifo")
		if err := syscall.Mkfifo(startedFIFO, 0o600); err != nil {
			t.Fatalf("mkfifo started: %v", err)
		}
		if err := syscall.Mkfifo(releaseFIFO, 0o600); err != nil {
			t.Fatalf("mkfifo release: %v", err)
		}

		releaseFile, err := os.OpenFile(releaseFIFO, os.O_RDWR, 0)
		if err != nil {
			t.Fatalf("open release fifo: %v", err)
		}
		defer releaseFile.Close()

		const originalContent = "recaptured-same-md5-text"
		if !updateText(originalContent) {
			t.Fatal("initial updateText failed")
		}

		var id string
		mu.Lock()
		for k := range clipboardhistory {
			id = k
		}
		mu.Unlock()
		if id == "" {
			t.Fatal("expected item in clipboardhistory")
		}

		config.TextEditorCmd = fmt.Sprintf("printf 'ready\\n' > %q; IFS= read -r _ < %q; printf 'stale-editor-content' > %%FILE%%", startedFIFO, releaseFIFO)

		editDone := make(chan struct{})
		go func() {
			defer close(editDone)
			Activate(false, id, ActionEdit, "", "", 0, nil)
		}()

		editorOpen := make(chan struct{})
		go func() {
			f, err := os.Open(startedFIFO)
			if err == nil {
				buf := make([]byte, 16)
				_, _ = f.Read(buf)
				_ = f.Close()
			}
			close(editorOpen)
		}()

		select {
		case <-editorOpen:
		case <-time.After(2 * time.Second):
			t.Fatal("timed out waiting for fake editor to open")
		}

		Activate(false, id, ActionRemove, "", "", 0, nil)
		if !updateText(originalContent) {
			t.Fatal("recapture updateText failed")
		}
		saveToFile()

		if _, err := releaseFile.WriteString("go\n"); err != nil {
			t.Fatalf("release fake editor: %v", err)
		}

		select {
		case <-editDone:
		case <-time.After(2 * time.Second):
			t.Fatal("ActionEdit did not finish after releasing fake editor")
		}

		mu.Lock()
		cur := clipboardhistory[id]
		var gotMem string
		if cur != nil {
			gotMem = cur.Content
		}
		mu.Unlock()

		if gotMem != originalContent {
			t.Fatalf("recaptured item Content = %q, want %q", gotMem, originalContent)
		}

		raw, err := os.ReadFile(file)
		if err != nil {
			t.Fatalf("read persisted history: %v", err)
		}
		var decoded map[string]*Item
		if err := gob.NewDecoder(bytes.NewReader(raw)).Decode(&decoded); err != nil {
			t.Fatalf("decode persisted history: %v", err)
		}
		if decoded[id] == nil || decoded[id].Content != originalContent {
			t.Fatalf("persisted recaptured item = %+v, want Content=%q", decoded[id], originalContent)
		}
	})

	t.Run("trim handles future timestamps safely", func(t *testing.T) {
		setupUpdateTextTest(t)
		config.MaxItems = 1

		future := time.Now().Add(time.Hour)
		clipboardhistory["a"] = &Item{Content: "older-future", Time: future}
		clipboardhistory["b"] = &Item{Content: "newer-future", Time: future.Add(time.Minute)}

		saveToFile()

		mu.Lock()
		_, hasA := clipboardhistory["a"]
		_, hasB := clipboardhistory["b"]
		mu.Unlock()

		if hasA || !hasB {
			t.Fatalf("expected trim() to evict oldest future entry 'a' and keep 'b' (hasA=%v, hasB=%v)", hasA, hasB)
		}
	})

	t.Run("concurrent Query State Activate and updateText", func(t *testing.T) {
		setupUpdateTextTest(t)
		setupFakeWlPaste(t, "text/plain\n")
		config.TextEditorCmd = "printf 'edited' > %FILE%"
		config.Command = "true"

		clipboardhistory["seed-1"] = &Item{
			Content: "seed clipboard alpha",
			Time:    time.Now(),
			State:   StateEditable,
		}
		clipboardhistory["seed-2"] = &Item{
			Content: "seed clipboard beta",
			Time:    time.Now(),
			State:   StateEditable,
		}

		var wg sync.WaitGroup

		wg.Add(1)
		go func() {
			defer wg.Done()
			for i := range 30 {
				updateText(fmt.Sprintf("concurrent clipboard text %d", i%10))
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			runes := []rune("clipboard")
			for range 40 {
				_ = Query(nil, "", nil, false, false, 0)
				_ = Query(nil, "clipboard", runes, false, false, 0)
				_ = State(Name)
			}
		}()

		wg.Add(1)
		go func() {
			defer wg.Done()
			modes := []string{ActionCombined, ActionTextOnly, ActionImagesOnly, ActionPinnedOnly}
			for i := range 30 {
				Activate(false, "", modes[i%len(modes)], "", "", 0, nil)
				if i%2 == 0 {
					Activate(false, "", ActionPause, "", "", 0, nil)
					Activate(false, "seed-1", ActionPin, "", "", 0, nil)
				} else {
					Activate(false, "", ActionUnpause, "", "", 0, nil)
					Activate(false, "seed-1", ActionUnpin, "", "", 0, nil)
				}
				if i%6 == 0 {
					Activate(false, "seed-2", ActionEdit, "", "", 0, nil)
					Activate(false, "seed-1", ActionCopy, "", "", 0, nil)
				}
			}
			Activate(false, "seed-2", ActionRemove, "", "", 0, nil)
			Activate(false, "", ActionRemoveAll, "", "", 0, nil)
		}()

		wg.Wait()
	})
}
