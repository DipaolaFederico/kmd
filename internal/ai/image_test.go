//go:build kmdai

package ai

import (
	"bytes"
	"encoding/json"
	"strings"
	"testing"
)

func TestDescribeImage(t *testing.T) {
	req, err := Description([]byte("\x89PNG..."), "png")
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(req.Messages)
	if err != nil {
		t.Fatal(err)
	}
	// the image goes as OpenAI's content parts, the system prompt as text
	want := `[{"role":"system","content":` + string(must(json.Marshal(imagePrompt))) + `},` +
		`{"role":"user","content":[{"type":"image_url","image_url":{"url":"data:image/png;base64,iVBORy4uLg=="}},{"type":"text","text":"Describe this image."}]}]`
	if string(body) != want {
		t.Errorf("messages:\n%s\nwant\n%s", body, want)
	}
}

func TestDescribeImageRefuses(t *testing.T) {
	for _, tc := range []struct {
		data   []byte
		format string
		want   string
	}{
		{bytes.Repeat([]byte{1}, MaxImage+1), "png", "the image is 2049 KiB: the local AI is sent images of at most 2048 KiB"},
		{[]byte("x"), "webp", `cannot read "webp" images`},
	} {
		if _, err := Description(tc.data, tc.format); err == nil || !strings.Contains(err.Error(), tc.want) {
			t.Errorf("%s of %d bytes: %v", tc.format, len(tc.data), err)
		}
	}
	if _, err := Description(bytes.Repeat([]byte{1}, MaxImage), "jpeg"); err != nil {
		t.Errorf("an image of MaxImage bytes: %v", err)
	}
}

// A message without an image keeps the plain string form.
func TestMessageWithoutImage(t *testing.T) {
	if b, _ := json.Marshal(Message{Role: "user", Content: "Hi"}); string(b) != `{"role":"user","content":"Hi"}` {
		t.Errorf("message %s", b)
	}
}

func must(b []byte, err error) []byte {
	if err != nil {
		panic(err)
	}
	return b
}
