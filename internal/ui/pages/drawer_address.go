package pages

import (
	"strconv"

	"github.com/flowcatalyst/framework/go/ui/kit"
)

// drawerAddressExpr is the Datastar expression behind drawerAddress: it puts
// the open record's own address (listPath + "/" + segment) in the address bar
// and the list's back when the drawer closes. open is the drawer's signal
// (the open record's id, "" when closed); segment is the signal holding the
// record's path segment, which is the same signal on every page whose record
// address is listPath/{id}.
//
// It is one expression (commas, no statements) because Datastar splits an
// attribute's script on semicolons. In order:
//
//   - while the address is the list's, its query (the filters, kept current
//     by the list's own ReplaceURL) is remembered on the element;
//   - with a record open, the address becomes the record's, but only from the
//     list's address or another record's: a deeper one (listPath/{id}/edit,
//     loaded as a page) is left as it was served;
//   - with none open, the list's address and remembered query are restored,
//     but only after a record was open here: a page that never opened a
//     drawer (listPath/new, say) keeps the address it was served at.
//
// The segment is escaped as url.PathEscape escapes it for the links the
// server renders (":" and "@" stay readable), so a record reached either way
// has one address. history.replaceState, as ds.ReplaceURL: no navigation and
// no history entry.
func drawerAddressExpr(open, segment, listPath string) string {
	base := strconv.Quote(listPath)
	isOpen, seg := "$"+kit.Signal(open), "$"+kit.Signal(segment)
	onListOrRecord := "(location.pathname === " + base + " || (location.pathname.startsWith(" + base + " + '/') && location.pathname.indexOf('/', " + strconv.Itoa(len(listPath)+1) + ") < 0))"
	return "(location.pathname === " + base + " && (el.dataset.q = location.search), " +
		isOpen + " ? (el.dataset.open = " + base + " + '/' + encodeURIComponent(" + seg + ").replaceAll('%3A', ':').replaceAll('%40', '@'), " +
		onListOrRecord + " && location.pathname + location.search !== el.dataset.open && history.replaceState(history.state, '', el.dataset.open)) : " +
		"(el.dataset.open && (delete el.dataset.open, history.replaceState(history.state, '', " + base + " + (el.dataset.q || '')))))"
}

// drawerAddressAfterFetch runs the same expression once a Datastar request has
// finished: a list patched while its drawer is open (a filter, an action in
// the drawer) replaces the address with the list's, and this puts the open
// record's back. The timeout lets the patched-in ReplaceURL element run first.
func drawerAddressAfterFetch(open, segment, listPath string) string {
	return "evt.detail.type === 'finished' && setTimeout(() => " + drawerAddressExpr(open, segment, listPath) + ")"
}
