//go:build integration

package pages

import (
	"context"
	"net/http"
	"net/url"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/application"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/client"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail"
	mailapi "github.com/flowcatalyst/flowcatalyst-go/internal/platform/mail/api"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/mailtype"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/testpg"
)

// The Mail pages against Postgres: every section renders for a reader; a pause is set and
// removed through the routes' operations; a reader gets no forms and cannot write.
func TestMailPages(t *testing.T) {
	ctx := context.Background()
	pool := testpg.Pool(t)
	testpg.EnsureApplication(t, "mailui")
	for _, q := range []string{`DELETE FROM mail_pauses`, `DELETE FROM mail_limits`} {
		_, err := pool.Exec(ctx, q)
		require.NoError(t, err)
	}
	page := &MailConsole{
		API: &mailapi.State{
			Pool: pool, Apps: application.NewRepository(pool), ClientConfigs: application.NewClientConfigRepo(pool),
			Clients: client.NewRepository(pool), MailTypes: mailtype.NewRepository(pool), UoW: testpg.NewUoW(t),
			Config: mail.Config{}.WithDefaults(), Repo: mail.NewRepository(pool),
		},
		Shell: shellForTest(),
	}
	const view, manage = "platform:admin:mail:view", "platform:admin:mail:manage"
	op := connUser(manage)
	for _, s := range []string{"deliveries", "types", "limits", "pauses", "senders", "suppressions"} {
		rec := serveMounted(t, op, req{target: "/ui/mail/" + s}, page)
		require.Equal(t, http.StatusOK, rec.Code, s)
	}

	rec := serveMounted(t, op, req{method: http.MethodPost, target: "/ui/mail/pauses", form: url.Values{"application": {"mailui"}}}, page)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	ps, err := page.API.Pauses(auth.WithContext(ctx, op))
	require.NoError(t, err)
	require.Len(t, ps, 1)

	rec = serveMounted(t, connUser(view), req{target: "/ui/mail/pauses"}, page)
	require.Equal(t, http.StatusOK, rec.Code)
	body := rec.Body.String()
	mustContain(t, body, "mail-pause-"+ps[0].ID, "Operator")
	assert.NotContains(t, body, "/resume")

	rec = serveMounted(t, connUser(view), req{method: http.MethodPost, target: "/ui/mail/pauses/" + ps[0].ID + "/resume"}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)
	rec = serveMounted(t, op, req{method: http.MethodPost, target: "/ui/mail/pauses/" + ps[0].ID + "/resume"}, page)
	require.Equal(t, http.StatusSeeOther, rec.Code, rec.Body.String())
	ps, err = page.API.Pauses(auth.WithContext(ctx, op))
	require.NoError(t, err)
	assert.Empty(t, ps)

	rec = serveMounted(t, connUser(), req{target: "/ui/mail/deliveries"}, page)
	assert.Equal(t, http.StatusForbidden, rec.Code)
}
