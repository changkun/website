// Copyright 2025 Changkun Ou. All rights reserved.
// Use of this source code is governed by a MIT
// license that can be found in the LICENSE file.

// Package ideas writes to the blog repository for the blog's editor. It
// turns an idea into a bilingual post with models behind the Lux gateway
// and commits it, and commits posts as they are written.
package ideas

import (
	"cmp"
	"context"
	"errors"
	"log"
	"os"
	"strings"

	"latere.ai/x/pkg/luxsdk"
)

// Default models. Lux matches names exactly, so they are spelled as the
// gateway's catalog lists them; any other spelling fails with model_not_found.
const (
	defaultModel      = "anthropic/claude-opus-5.5"
	defaultTitleModel = "anthropic/claude-haiku-5.5"
)

// Service writes to the blog repository. A nil *Service has no credentials.
type Service struct {
	log    *log.Logger
	llm    *llmClient
	github *githubClient
	photos *photoClient // nil without OPENAI_API_KEY: figures are diagrams only
	render renderer     // nil without an SVG renderer: diagrams go unreviewed
}

// New configures the service from the environment. It returns nil if LLM_API_KEY
// or GIT_TOKEN is unset, or GIT_REPO is not owner/repo, so a host without
// secrets still serves the site.
func New(l *log.Logger) *Service {
	gitToken := os.Getenv("GIT_TOKEN")
	if os.Getenv("LLM_API_KEY") == "" || gitToken == "" {
		l.Println("publishing is unconfigured, LLM_API_KEY and GIT_TOKEN are required")
		return nil
	}

	gitRepo := cmp.Or(os.Getenv("GIT_REPO"), "changkun/blog")
	owner, repo, ok := strings.Cut(gitRepo, "/")
	if !ok || owner == "" || repo == "" {
		l.Printf("publishing is unconfigured, GIT_REPO must be owner/repo, got %q", gitRepo)
		return nil
	}

	s := newWriter(l)
	s.github = &githubClient{
		token:   gitToken,
		owner:   owner,
		repo:    repo,
		name:    cmp.Or(os.Getenv("GIT_COMMITTER_NAME"), "Changkun Ou"),
		email:   cmp.Or(os.Getenv("GIT_COMMITTER_EMAIL"), "hi+ideas@changkun.de"),
		baseURL: os.Getenv("GIT_API_URL"),
	}
	return s
}

// NewFigures configures the models and the photos from the environment as
// New does, without GitHub, for TryFigures. It fails if LLM_API_KEY is
// unset.
func NewFigures(l *log.Logger) (*Service, error) {
	if os.Getenv("LLM_API_KEY") == "" {
		return nil, errors.New("LLM_API_KEY is unset")
	}
	return newWriter(l), nil
}

// newWriter returns a service with the models of the environment, the
// photos when OPENAI_API_KEY is set, and the SVG renderer on PATH, if any.
//
// The gateway URL is always passed to luxsdk, which would otherwise read
// LUX_BASE_URL.
func newWriter(l *log.Logger) *Service {
	s := &Service{
		log: l,
		llm: &llmClient{
			lux:        luxsdk.New(cmp.Or(os.Getenv("LLM_BASE_URL"), luxsdk.DefaultBaseURL), luxsdk.WithAPIKey(os.Getenv("LLM_API_KEY"))),
			model:      cmp.Or(os.Getenv("LLM_MODEL"), defaultModel),
			titleModel: cmp.Or(os.Getenv("LLM_TITLE_MODEL"), defaultTitleModel),
			log:        l,
		},
		render: findRenderer(),
	}
	if key := os.Getenv("OPENAI_API_KEY"); key != "" {
		s.photos = &photoClient{key: key}
	} else {
		l.Println("figures are diagrams only, photos need OPENAI_API_KEY")
	}
	if s.render == nil {
		l.Println("figures are not reviewed, no SVG renderer (resvg or rsvg-convert) is on PATH")
	}
	return s
}

// idea is an idea to publish: its content, and its title if it has one.
type idea struct {
	Title   string
	Content string
}

// Upload stores data in the blog repository, to be committed with a page
// later, and returns its SHA.
func (s *Service) Upload(ctx context.Context, data []byte) (string, error) {
	return s.github.upload(ctx, data)
}

// Download returns a file stored with Upload.
func (s *Service) Download(ctx context.Context, sha string) ([]byte, error) {
	return s.github.download(ctx, sha)
}

// Create commits files as a new page at root, a file or a folder of the
// blog repository. It fails with ErrExists if root is taken.
func (s *Service) Create(ctx context.Context, root string, files []File, msg string) error {
	return s.github.create(ctx, root, files, sanitizeCommitMsg(msg))
}

// Update commits files over the page whose markdown is file, and deletes
// the paths of remove, in one commit. It fails with ErrChanged if file is
// no longer the blob base.
func (s *Service) Update(ctx context.Context, file, base string, files []File, remove []string, msg string) error {
	return s.github.update(ctx, file, base, files, remove, sanitizeCommitMsg(msg))
}

// PublishIdea writes up and publishes an idea in the background, with files
// beside it.
func (s *Service) PublishIdea(title, content string, files []Attachment) {
	go s.processIdea(idea{Title: title, Content: content}, files)
}
