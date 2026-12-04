package server

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/external_gateway/internal/policy"
)

// EG0085: slack.file_content serves images and PDF as base64.

var slackPNG = "\x89PNG\r\n\x1a\n\x00\x00\x00\rIHDR\x00\xff\xfe"

func decodeContent(t *testing.T, out map[string]interface{}) []byte {
	t.Helper()
	if out["encoding"] != "base64" {
		t.Fatalf("encoding = %v, want base64", out["encoding"])
	}
	got, err := base64.StdEncoding.DecodeString(out["content"].(string))
	if err != nil {
		t.Fatalf("content is not base64: %v", err)
	}
	return got
}

func TestSlackFileContentServesImageAndPDF(t *testing.T) {
	cases := []struct{ name, mimetype, contentType, body string }{
		{"png", "image/png", "image/png", slackPNG},
		{"jpeg upper with params", "IMAGE/JPEG; q=1", "image/jpeg", "\xff\xd8\xff\xe0\x00\x10JFIF"},
		{"gif", "image/gif", "image/gif", "GIF89a\x01\x00"},
		{"webp", "image/webp", "image/webp", "RIFF\x00\x00\x00\x00WEBPVP8 "},
		{"pdf", "application/pdf", "application/pdf", "%PDF-1.7\n\x00\xff binary"},
		{"png with type parameters", "image/png", "Image/PNG; x=y", slackPNG},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			f := &slackFileFixture{mimetype: c.mimetype, size: int64(len(c.body)), urlPrivate: goodURL, fileBody: c.body, contentType: c.contentType}
			out, err := f.run(t)
			if err != nil {
				t.Fatal(err)
			}
			if got := decodeContent(t, out); !bytes.Equal(got, []byte(c.body)) {
				t.Fatalf("decoded content differs: % x", got)
			}
			file := out["file"].(map[string]interface{})
			if file["mimetype"] != c.mimetype || file["id"] != testFileID {
				t.Fatalf("unexpected file block: %v", file)
			}
		})
	}
}

func TestSlackFileContentNoContentTypeServed(t *testing.T) {
	f := &slackFileFixture{mimetype: "image/png", size: int64(len(slackPNG)), urlPrivate: goodURL, fileBody: slackPNG, noContentType: true}
	out, err := f.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if got := decodeContent(t, out); !bytes.Equal(got, []byte(slackPNG)) {
		t.Fatal("decoded content differs")
	}
}

func TestSlackFileContentInvalidUTF8Text(t *testing.T) {
	f := &slackFileFixture{mimetype: "text/plain", size: 4, urlPrivate: goodURL, fileBody: "ab\xffc", contentType: "text/plain"}
	out, err := f.run(t)
	if err != nil {
		t.Fatal(err)
	}
	if out["encoding"] != "text" || !strings.Contains(out["content"].(string), "�") {
		t.Fatalf("encoding=%v content=%q", out["encoding"], out["content"])
	}
}

func TestSlackFileContentUnservedTypesDenied(t *testing.T) {
	for _, m := range []string{"application/zip", "image/svg+xml", "text/html", ""} {
		t.Run(m, func(t *testing.T) {
			f := &slackFileFixture{mimetype: m, size: 1, urlPrivate: goodURL, fileBody: "x"}
			_, err := f.run(t)
			var cd *policy.ConstraintDenied
			if !errors.As(err, &cd) {
				t.Fatalf("err = %v, want ConstraintDenied", err)
			}
			if !strings.Contains(cd.Detail, fmt.Sprintf("%q", m)) {
				t.Fatalf("detail %q does not name the type %q", cd.Detail, m)
			}
			if f.gotFileAuth {
				t.Fatal("file was downloaded")
			}
		})
	}
}

func TestSlackFileContentClassMismatch(t *testing.T) {
	cases := map[string]*slackFileFixture{
		"text downloaded as png":  {mimetype: "text/plain", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "image/png"},
		"png downloaded as html":  {mimetype: "image/png", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "text/html"},
		"pdf downloaded as image": {mimetype: "application/pdf", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "image/png"},
		"pdf downloaded as html":  {mimetype: "application/pdf", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "text/html"},
		"png as octet-stream":     {mimetype: "image/png", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "application/octet-stream"},
	}
	for name, f := range cases {
		t.Run(name, func(t *testing.T) {
			out, err := f.run(t)
			if err == nil || out != nil {
				t.Fatalf("expected a refusal, got %v", out)
			}
			var cd *policy.ConstraintDenied
			if errors.As(err, &cd) {
				t.Fatalf("a Content-Type mismatch is a plain error, got ConstraintDenied: %v", err)
			}
		})
	}
}

func TestSlackFileContentCaps(t *testing.T) {
	const tenMB = 10 << 20
	big := strings.Repeat("\x00", 2<<20)

	t.Run("listed size over default cap", func(t *testing.T) {
		f := &slackFileFixture{mimetype: "image/png", size: slackFileMaxBytes + 1, urlPrivate: goodURL, fileBody: "x"}
		_, err := f.run(t)
		var cd *policy.ConstraintDenied
		if !errors.As(err, &cd) || f.gotFileAuth {
			t.Fatalf("err = %v, downloaded = %v; want ConstraintDenied before download", err, f.gotFileAuth)
		}
	})
	t.Run("body over cap", func(t *testing.T) {
		f := &slackFileFixture{mimetype: "image/png", size: 1, urlPrivate: goodURL, fileBody: big, contentType: "image/png"}
		_, err := f.run(t)
		var cd *policy.ConstraintDenied
		if err == nil || errors.As(err, &cd) || !strings.Contains(err.Error(), "exceeds") {
			t.Fatalf("err = %v, want a plain body-limit error", err)
		}
	})
	// A non-default op cap of 100 bytes: size and body at the cap pass, one over fails.
	t.Run("op cap boundary", func(t *testing.T) {
		at := strings.Repeat("\x01", 100)
		ok := &slackFileFixture{mimetype: "image/png", size: 100, urlPrivate: goodURL, fileBody: at, contentType: "image/png", maxBytes: 100}
		if _, err := ok.run(t); err != nil {
			t.Fatalf("at cap: %v", err)
		}
		listed := &slackFileFixture{mimetype: "image/png", size: 101, urlPrivate: goodURL, fileBody: at, contentType: "image/png", maxBytes: 100}
		var cd *policy.ConstraintDenied
		if _, err := listed.run(t); !errors.As(err, &cd) || listed.gotFileAuth {
			t.Fatalf("listed 101: err = %v, downloaded = %v", err, listed.gotFileAuth)
		}
		body := &slackFileFixture{mimetype: "image/png", size: 100, urlPrivate: goodURL, fileBody: at + "x", contentType: "image/png", maxBytes: 100}
		if _, err := body.run(t); err == nil || !strings.Contains(err.Error(), "exceeds 100 bytes") {
			t.Fatalf("body 101: err = %v", err)
		}
	})
	t.Run("2 MB image under 10 MB op cap", func(t *testing.T) {
		f := &slackFileFixture{mimetype: "image/png", size: int64(len(big)), urlPrivate: goodURL, fileBody: big, contentType: "image/png", maxBytes: tenMB}
		out, err := f.run(t)
		if err != nil {
			t.Fatal(err)
		}
		if got := decodeContent(t, out); len(got) != len(big) {
			t.Fatalf("decoded %d bytes, want %d", len(got), len(big))
		}
	})
	for _, capBytes := range []int64{0, tenMB} {
		t.Run(fmt.Sprintf("files.info over 1 MB, op cap %d", capBytes), func(t *testing.T) {
			pad := `,"pad":"` + strings.Repeat("a", slackFileMaxBytes+10) + `"`
			f := &slackFileFixture{mimetype: "image/png", size: 1, urlPrivate: goodURL, fileBody: "x", contentType: "image/png", extraInfo: pad, maxBytes: capBytes}
			if _, err := f.run(t); err == nil || !strings.Contains(err.Error(), "files.info") {
				t.Fatalf("cap %d: err = %v, want a files.info failure", capBytes, err)
			}
			if f.gotFileAuth {
				t.Fatal("file was downloaded")
			}
		})
	}
}
