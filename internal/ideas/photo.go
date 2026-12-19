// Copyright 2026 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

package ideas

import (
	"bytes"
	"cmp"
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

// photoClient makes the photos of figures with OpenAI's Image API. Lux
// carries text models only, so this is the one model call that does not go
// through the gateway.
type photoClient struct {
	key     string
	baseURL string // API root; empty means https://api.openai.com/v1
}

// How a photo is made: the fast GPT Image model, landscape for a column of
// text, at medium quality, as WebP. A photo fills the width of the deep
// dive on a computer and opens larger with a tap, so 1536 pixels across
// is enough.
const (
	photoModel       = "gpt-image-2.6-flare"
	photoSize        = "1536x1024"
	photoQuality     = "medium"
	photoCompression = 80
	photoTimeout     = 3 * time.Minute
	maxPhotoBytes    = 4 << 20
)

// generate returns a photo made from prompt, as WebP.
func (c *photoClient) generate(ctx context.Context, prompt string) ([]byte, error) {
	ctx, cancel := context.WithTimeout(ctx, photoTimeout)
	defer cancel()
	body, err := json.Marshal(map[string]any{
		"model":              photoModel,
		"prompt":             prompt,
		"size":               photoSize,
		"quality":            photoQuality,
		"output_format":      "webp",
		"output_compression": photoCompression,
		"n":                  1,
	})
	if err != nil {
		return nil, err
	}
	u := strings.TrimSuffix(cmp.Or(c.baseURL, "https://api.openai.com/v1"), "/") + "/images/generations"
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, u, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	// The base64 of the largest photo kept, and the rest of the reply.
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxPhotoBytes*2))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		var e struct {
			Error struct {
				Message string `json:"message"`
			} `json:"error"`
		}
		_ = json.Unmarshal(raw, &e)
		return nil, fmt.Errorf("image API: %d %s", resp.StatusCode, cmp.Or(e.Error.Message, http.StatusText(resp.StatusCode)))
	}
	var out struct {
		Data []struct {
			B64 string `json:"b64_json"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &out); err != nil {
		return nil, fmt.Errorf("image API: %w", err)
	}
	if len(out.Data) == 0 || out.Data[0].B64 == "" {
		return nil, errors.New("image API: no image in the reply")
	}
	img, err := base64.StdEncoding.DecodeString(out.Data[0].B64)
	if err != nil {
		return nil, fmt.Errorf("image API: %w", err)
	}
	if !isWebP(img) || len(img) > maxPhotoBytes {
		return nil, fmt.Errorf("image API: the reply is not a WebP of at most %d bytes", maxPhotoBytes)
	}
	return img, nil
}

// isWebP reports whether b starts as a WebP file does.
func isWebP(b []byte) bool {
	return len(b) > 12 && string(b[:4]) == "RIFF" && string(b[8:12]) == "WEBP"
}
