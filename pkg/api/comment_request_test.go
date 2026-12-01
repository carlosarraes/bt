package api

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
)

func TestBuildAddCommentRequest(t *testing.T) {
	parentID := 12344
	zero := 0
	negative := -1

	tests := []struct {
		name       string
		body       string
		inline     *PullRequestCommentInline
		parentID   *int
		wantParent int // 0 means no parent expected
		wantInline bool
	}{
		{
			name:     "top level comment",
			body:     "looks good",
			parentID: nil,
		},
		{
			// The original bug: --reply-to was accepted, validated, then dropped, so
			// the reply silently posted as a top-level comment.
			name:       "reply carries its parent",
			body:       "done",
			parentID:   &parentID,
			wantParent: 12344,
		},
		{
			name:       "inline comment",
			body:       "extract this",
			inline:     &PullRequestCommentInline{Path: "src/auth.go", To: 15},
			wantInline: true,
		},
		{
			name:     "zero parent id is not a parent",
			body:     "hi",
			parentID: &zero,
		},
		{
			name:     "negative parent id is not a parent",
			body:     "hi",
			parentID: &negative,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			request := BuildAddCommentRequest(tt.body, tt.inline, tt.parentID)

			require.NotNil(t, request.Content)
			assert.Equal(t, tt.body, request.Content.Raw)

			if tt.wantParent == 0 {
				assert.Nil(t, request.Parent)
			} else {
				require.NotNil(t, request.Parent, "reply must carry a parent")
				assert.Equal(t, tt.wantParent, request.Parent.ID)
			}

			if tt.wantInline {
				require.NotNil(t, request.Inline)
			} else {
				assert.Nil(t, request.Inline)
			}
		})
	}
}

func TestBuildAddCommentRequest_WireShape(t *testing.T) {
	parentID := 914861422
	body := "Agora os docs cobertos são contados pela janela created_at → current_period_end de cada Custom, então usam `cached_property`."

	raw, err := json.Marshal(BuildAddCommentRequest(body, nil, &parentID))
	require.NoError(t, err)

	// Bitbucket wants exactly content.raw + parent.id. Sending content.type,
	// markup, or html is rejected as "extra keys not allowed".
	var decoded map[string]any
	require.NoError(t, json.Unmarshal(raw, &decoded))
	assert.Equal(t, map[string]any{"raw": body}, decoded["content"])
	assert.Equal(t, map[string]any{"id": float64(parentID)}, decoded["parent"])
	assert.NotContains(t, decoded, "type")
	assert.NotContains(t, decoded, "inline")

	content, ok := decoded["content"].(map[string]any)
	require.True(t, ok)
	assert.NotContains(t, content, "type")
	assert.NotContains(t, content, "markup")
	assert.NotContains(t, content, "html")

	// Accents, arrows, and backticks must survive JSON encoding as UTF-8.
	assert.Contains(t, string(raw), "então")
	assert.Contains(t, string(raw), "→")
	assert.Contains(t, string(raw), "`cached_property`")

	topLevel, err := json.Marshal(BuildAddCommentRequest("hi", nil, nil))
	require.NoError(t, err)
	assert.JSONEq(t, `{"content":{"raw":"hi"}}`, string(topLevel))
}

func TestPullRequestService_AddCommentReplyPayload(t *testing.T) {
	parentID := 914861422
	body := "Faz sentido. created_at → current_period_end e `cached_property`."
	var gotBody []byte

	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		assert.Equal(t, http.MethodPost, r.Method)
		assert.Equal(t, "/repositories/truora/api/pullrequests/5330/comments", r.URL.Path)

		var err error
		gotBody, err = io.ReadAll(r.Body)
		require.NoError(t, err)

		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusCreated)
		_, _ = w.Write([]byte(`{"type":"pullrequest_comment","id":999,"content":{"raw":"ok"},"parent":{"id":914861422}}`))
	}))
	defer server.Close()

	mockAuth := &MockAuthManager{}
	mockAuth.On("SetHTTPHeaders", mock.Anything).Return(nil)
	client, err := NewClient(mockAuth, &ClientConfig{
		BaseURL:       server.URL,
		Timeout:       5 * time.Second,
		RetryAttempts: 1,
		UserAgent:     "bt/test",
	})
	require.NoError(t, err)

	comment, err := client.PullRequests.AddComment(context.Background(), "truora", "api", 5330, body, nil, &parentID)
	require.NoError(t, err)
	require.NotNil(t, comment)
	assert.Equal(t, 999, comment.ID)

	var decoded map[string]any
	require.NoError(t, json.Unmarshal(gotBody, &decoded))
	assert.Equal(t, map[string]any{"raw": body}, decoded["content"])
	assert.Equal(t, map[string]any{"id": float64(parentID)}, decoded["parent"])
	assert.Len(t, decoded, 2)
	assert.JSONEq(t, `{"content":{"raw":"Faz sentido. created_at → current_period_end e `+"`cached_property`"+`."},"parent":{"id":914861422}}`, string(gotBody))
}
