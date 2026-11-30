package pr

import (
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/carlosarraes/bt/pkg/api"
	"github.com/carlosarraes/bt/pkg/auth"
	"github.com/carlosarraes/bt/pkg/output"
	"github.com/stretchr/testify/require"
)

type stubAuth struct{}

func (stubAuth) Authenticate(context.Context) error { return nil }
func (stubAuth) GetAuthenticatedUser(context.Context) (*auth.User, error) {
	return &auth.User{AccountID: "me"}, nil
}
func (stubAuth) SetHTTPHeaders(*http.Request) error            { return nil }
func (stubAuth) IsAuthenticated(context.Context) (bool, error) { return true, nil }
func (stubAuth) Refresh(context.Context) error                 { return nil }
func (stubAuth) Logout() error                                 { return nil }
func (stubAuth) GetMethod() auth.AuthMethod                    { return auth.AuthMethodAPIToken }

// useTestServer points every command in this package at an httptest server
// for the duration of the test. Formatted (json/yaml) output goes to the
// returned buffer.
func useTestServer(t *testing.T, handler http.HandlerFunc) *bytes.Buffer {
	t.Helper()
	server := httptest.NewServer(handler)
	t.Cleanup(server.Close)

	client, err := api.NewClient(stubAuth{}, &api.ClientConfig{BaseURL: server.URL, Timeout: 5 * time.Second, RetryAttempts: 1, UserAgent: "bt/test"})
	require.NoError(t, err)

	var formatted bytes.Buffer
	original := newCommandContext
	newCommandContext = func(_ context.Context, format string, noColor bool, _ ...bool) (*PRContext, error) {
		formatter, err := output.NewFormatter(output.Format(format), &output.FormatterOptions{NoColor: noColor, Writer: &formatted})
		if err != nil {
			return nil, err
		}
		return &PRContext{Client: client, Workspace: "w", Repository: "r", Formatter: formatter}, nil
	}
	t.Cleanup(func() { newCommandContext = original })
	return &formatted
}
