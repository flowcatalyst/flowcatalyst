package pages

import (
	"cmp"
	"context"
	"net/url"
	"slices"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/searchkey"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// The "Find by key" view of the events and dispatch jobs pages: a record is
// found by a key an application declared searchable (migration 180) and the
// key's exact value, for one client. Both pages share the URL state, the
// key and client choices and the form; the reads are the repositories'
// FindByKey. The view is part of the URL (view=key) so a search can be linked.

const (
	keyViewParam = "view"
	keyViewKey   = "key"

	// keyCapText is shown when a search matched more records than the cap.
	keyCapText = "Showing the newest 1,000 matches. Narrow the date range or add a filter."
	// keyHintText is the empty state until a client, a key and a value are chosen.
	keyHintText = "Choose a client and a key, enter the value to look for, then press Search."
)

// KeyDirectory reads the keys applications declared searchable;
// *searchkey.Repository satisfies it. The console reads the table, not the
// stream processor's cache, which a console node does not necessarily run.
type KeyDirectory interface {
	ListAll(ctx context.Context) ([]searchkey.SearchableKey, error)
}

// keySearch is the Find by key part of a page's URL: On for the view,
// then the client, key and value searched.
type keySearch struct {
	On                 bool
	Client, Key, Value string
}

func parseKeySearch(v url.Values) keySearch {
	if v.Get(keyViewParam) != keyViewKey {
		return keySearch{}
	}
	return keySearch{On: true, Client: clipQuery(v.Get("client")), Key: clipQuery(v.Get("key")), Value: strings.TrimSpace(clipQuery(v.Get("value")))}
}

func (k keySearch) values() url.Values {
	v := url.Values{}
	if !k.On {
		return v
	}
	v.Set(keyViewParam, keyViewKey)
	for name, val := range map[string]string{"client": k.Client, "key": k.Key, "value": k.Value} {
		if val != "" {
			v.Set(name, val)
		}
	}
	return v
}

// ready reports whether the search names everything a read needs; until it
// does no read happens.
func (k keySearch) ready() bool { return k.Client != "" && k.Key != "" && k.Value != "" }

// keyTabs are the two tabs at the top of a page.
type keyTabs struct {
	BrowseHref, KeyHref string
	// OnKey is true on the Find by key tab.
	OnKey bool
}

// keyPanel is the Find by key form and what it says about the result.
type keyPanel struct {
	// ID prefixes the element ids; FormID is the toolbar form the fields
	// submit with; Live is the Datastar action that reads that form.
	ID, FormID, Live string
	Clients, Keys    []kit.Option
	Client, Key      string
	Value            string
	From, To         string
	// NoKeys: no key is declared, so the tab shows a message and no form.
	NoKeys bool
	// Notice is the line under the form (the cap message), empty for none.
	Notice string
}

// noticeID is the element the live reads patch.
func (p keyPanel) noticeID() string { return p.ID + "-notice" }

// declaredKeyOptions lists the declared keys the caller's applications have,
// one option per key name (the same key name declared by several applications
// is one option, labelled with them). A caller confined to some applications
// sees only those applications' keys.
func declaredKeyOptions(ctx context.Context, dir KeyDirectory, apps ApplicationStore, ac *auth.AuthContext) ([]kit.Option, error) {
	all, err := dir.ListAll(ctx)
	if err != nil {
		return nil, usecase.Internal("REPO", "list searchable keys failed", err)
	}
	var allowed map[string]bool
	if ac.IsApplicationScoped() {
		allowed = map[string]bool{}
		if apps != nil {
			list, err := apps.FindWithFilters(ctx, nil, nil)
			if err != nil {
				return nil, usecase.Internal("REPO", "find applications failed", err)
			}
			for _, a := range list {
				if ac.CanAccessApplication(string(a.ID)) {
					allowed[a.Code] = true
				}
			}
		}
	}
	byKey := map[string][]string{}
	for _, k := range all {
		if allowed != nil && !allowed[k.ApplicationCode] {
			continue
		}
		if !slices.Contains(byKey[k.Key], k.ApplicationCode) {
			byKey[k.Key] = append(byKey[k.Key], k.ApplicationCode)
		}
	}
	opts := make([]kit.Option, 0, len(byKey))
	for key, appCodes := range byKey {
		slices.Sort(appCodes)
		opts = append(opts, kit.Option{Value: key, Label: key + " (" + strings.Join(appCodes, ", ") + ")"})
	}
	slices.SortFunc(opts, func(a, b kit.Option) int { return cmp.Compare(a.Value, b.Value) })
	return opts, nil
}

// withChosenOption keeps a chosen value that is not an option (a linked
// search for a key since removed), so the form shows what was searched.
func withChosenOption(opts []kit.Option, chosen string) []kit.Option {
	if chosen == "" || slices.ContainsFunc(opts, func(o kit.Option) bool { return o.Value == chosen }) {
		return opts
	}
	return append(slices.Clone(opts), kit.Option{Value: chosen, Label: chosen})
}

// keyClientOptions are the Client choices of a key search: the caller's
// clients, then "(no client)" for the records that have none (the platform's
// own events and jobs carry keys too). Which of those a scoped caller sees is
// the list's own rule, applied when the matches are read.
func keyClientOptions(clients []kit.Option, chosen string) []kit.Option {
	if chosen == searchkey.NoClient {
		chosen = ""
	}
	out := slices.Clone(withChosenOption(clients, chosen))
	return append(out, kit.Option{Value: searchkey.NoClient, Label: "(no client)"})
}

// preselected is the client the form shows chosen: the one in the URL, else the
// caller's only client. Showing it chosen runs nothing; the search does when it
// is submitted.
func preselected(chosen string, clients []kit.Option) string {
	if chosen == "" && len(clients) == 1 {
		return clients[0].Value
	}
	return chosen
}
