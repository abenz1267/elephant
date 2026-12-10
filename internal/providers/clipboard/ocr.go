package main

import "strings"

func runOCR(imgPath string) string {
	cmd, cancel := timedCmd(ocrTimeout, "tesseract", imgPath, "stdout")
	defer cancel()
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
