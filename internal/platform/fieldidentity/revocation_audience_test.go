package fieldidentity

import (
	"go/ast"
	"go/parser"
	"go/token"
	"os"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/flowcatalyst/go-sdk/usecase"
)

func TestAddressedCopies(t *testing.T) {
	ec := usecase.ExecutionContext{CorrelationID: "corr", PrincipalID: "prn"}
	data := map[string]any{"workerId": "fwk1", "clientId": "clt1", "workerCode": "W1"}
	rec := newRevocation(ec, WorkerSuspendedType, "field-worker", "fwk1", data, []string{"orders", "yard"})
	assert.Empty(t, rec.AudienceApplicationCode(), "the record is unaddressed")

	copies := rec.AddressedCopies()
	require.Len(t, copies, 2)
	for n, want := range []string{"orders", "yard"} {
		c, ok := copies[n].(Event)
		require.True(t, ok)
		assert.Equal(t, want, c.AudienceApplicationCode())
		assert.Equal(t, rec.EventType(), c.EventType())
		assert.Equal(t, rec.Subject(), c.Subject())
		assert.Equal(t, rec.MessageGroup(), c.MessageGroup())
		assert.Equal(t, rec.Time(), c.Time())
		assert.Equal(t, rec.EventID(), c.CausationID(), "the record is the copy's causation")
		assert.Equal(t, "corr", c.CorrelationID())
		assert.NotEqual(t, rec.EventID(), c.EventID())
		got, err := c.ToDataJSON()
		require.NoError(t, err)
		want, err := rec.ToDataJSON()
		require.NoError(t, err)
		assert.JSONEq(t, string(want), string(got), "the framework's handler reads the same data")
		assert.Nil(t, c.AddressedCopies(), "a copy is not copied again")
	}

	none := newRevocation(ec, DeviceRevokedType, "field-device", "fdv1", data, nil)
	assert.Empty(t, none.AddressedCopies(), "concerning no application, only the record is written")
	assert.Nil(t, NewEvent(ec, WorkerCreatedType, "field-worker", "fwk1", data).AddressedCopies())
}

// Every revocation is built with newRevocation (or sessionsRevokedEvent, which
// uses it), so none is written without its audience: an event built with
// NewEvent for one of the three types would reach no application.
func TestRevocationsAreNotBuiltWithNewEvent(t *testing.T) {
	revocations := map[string]bool{"WorkerSuspendedType": true, "DeviceRevokedType": true, "SessionRevokedType": true}
	entries, err := os.ReadDir(".")
	require.NoError(t, err)
	fset := token.NewFileSet()
	for _, e := range entries {
		name := e.Name()
		if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
			continue
		}
		f, err := parser.ParseFile(fset, name, nil, 0)
		require.NoError(t, err)
		ast.Inspect(f, func(n ast.Node) bool {
			call, ok := n.(*ast.CallExpr)
			if !ok || len(call.Args) < 2 {
				return true
			}
			if fn, ok := call.Fun.(*ast.Ident); !ok || fn.Name != "NewEvent" {
				return true
			}
			if id, ok := call.Args[1].(*ast.Ident); ok && revocations[id.Name] {
				t.Errorf("%s: %s is built with NewEvent; use newRevocation with its audience", fset.Position(call.Pos()), id.Name)
			}
			return true
		})
	}
}
