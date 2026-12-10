package pages

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/go-chi/chi/v5"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/partitioninfo"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/auth"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/flowcatalyst-go/internal/ui/shell"
	"github.com/flowcatalyst/framework/go/ui/ds"
	"github.com/flowcatalyst/framework/go/ui/kit"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// PartitionReader is the slice of partitioninfo.Reader the page reads.
type PartitionReader interface {
	Tables(ctx context.Context, now time.Time) ([]partitioninfo.Table, error)
	Table(ctx context.Context, name string, now time.Time) (*partitioninfo.TableDetail, error)
}

// partitionSnapshotReader is an optional single-transaction snapshot interface
// implemented by *partitioninfo.Reader so full-page /ui/partitions/{table}
// loads avoid running two separate catalog scans back-to-back.
type partitionSnapshotReader interface {
	AllDetails(ctx context.Context, now time.Time) ([]partitioninfo.TableDetail, error)
}

// Partitions is the Partitions page (/ui/partitions): every partitioned table of the platform
// database, how it is set up and what partitions it holds, with a warning when the current or the
// next period has no partition to take an insert. Read-only, over the Postgres catalog and the
// stream partition manager's record of its last pass. Anchor callers only, as the platform's
// other operator pages without a permission of their own.
type Partitions struct {
	Reader PartitionReader
	Shell  *shell.Shell
	// Now is the clock the coverage is judged against; nil means the wall clock.
	Now func() time.Time
}

const (
	partitionsPath = "/ui/partitions"
	partDrawerID   = "partitions-drawer"
	partDrawerSig  = "selPartition"
)

// partTableName is the shape of a table name the page opens in its drawer: an unquoted Postgres
// identifier. It keeps the name safe to put in a URL and a Datastar expression; the name is only
// ever compared with what the catalog returned.
var partTableName = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_$]{0,62}$`)

// Mount registers the page's routes (read-only: no POSTs).
func (h *Partitions) Mount(r chi.Router) {
	r.Get("/partitions", h.list)
	r.Get("/partitions/{table}", h.detail)
}

func (h *Partitions) now() time.Time {
	if h.Now != nil {
		return h.Now().UTC()
	}
	return time.Now().UTC()
}

// ── view model ─────────────────────────────────────────────────────────

type partRow struct {
	Name, Href, Key, Granularity string
	Partitions                   int
	Covers, Rows, Size           string
	Managed                      bool
	Retention, Ahead             string
	Pass                         *partPass
	Status                       partStatus
}

type partPass struct {
	At    time.Time
	OK    bool
	Error string
}

type partStatus struct {
	Label    string
	Severity kit.TagSeverity
	// Attention is set for a state that needs someone to act.
	Attention bool
}

type partitionsView struct {
	Rows                []partRow
	Parents, Partitions int
	TotalSize           string
	Attention           []string
	Danger              bool
	Drawer              *partDetail
}

func (h *Partitions) list(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := auth.RequireAnchor(auth.FromContext(ctx)); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view, err := h.listView(ctx)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	h.renderPage(w, r, view)
}

func (h *Partitions) renderPage(w http.ResponseWriter, r *http.Request, view partitionsView) {
	h.Shell.Render(w, r, shell.Page{Title: "Partitions", Path: partitionsPath}, partitionsPage(view))
}

func (h *Partitions) listView(ctx context.Context) (partitionsView, error) {
	tables, err := h.Reader.Tables(ctx, h.now())
	if err != nil {
		return partitionsView{}, usecase.Internal("REPO", "reading the partitions failed", err)
	}
	return buildPartitionsView(tables), nil
}

func buildPartitionsView(tables []partitioninfo.Table) partitionsView {
	v := partitionsView{Parents: len(tables)}
	var bytes int64
	for i := range tables {
		t := &tables[i]
		row := toPartRow(t)
		v.Rows = append(v.Rows, row)
		v.Partitions += t.Partitions
		bytes += t.TotalBytes
		if row.Status.Attention {
			v.Attention = append(v.Attention, t.Name)
		}
		if row.Status.Attention && t.Coverage == partitioninfo.CoverageCurrentMissing {
			v.Danger = true
		}
	}
	v.TotalSize = byteSize(bytes)
	return v
}

func toPartRow(t *partitioninfo.Table) partRow {
	row := partRow{
		Name: t.Name, Href: partitionsURL(t.Name), Key: t.KeyDef, Granularity: string(t.Granularity), Partitions: t.Partitions,
		Covers: partCovers(t.Earliest, t.Latest), Rows: partRows(t.EstRows, t.RowsKnown), Size: byteSize(t.TotalBytes),
		Status: partStatusOf(t),
	}
	if p := t.Pass; p != nil {
		row.Managed = true
		row.Retention = strconv.Itoa(p.RetentionDays) + " days"
		row.Ahead = strconv.Itoa(p.Ahead)
		row.Pass = &partPass{At: p.EndedAt, OK: p.OK, Error: p.Error}
	}
	return row
}

func partitionsURL(table string) string { return partitionsPath + "/" + url.PathEscape(table) }

// partStatusOf is the status badge: coverage first, then stuck concurrent
// detaches, index problems, and failed manager passes.
func partStatusOf(t *partitioninfo.Table) partStatus {
	// A table with no partitions that the stream manager does not own is one whose owner has not
	// started (the push log while the push gateway is off): nothing writes to it, so it is not an
	// alarm. A managed table with none is.
	if t.Partitions == 0 && t.Pass == nil {
		return partStatus{Label: "No partitions", Severity: kit.TagSecondary}
	}
	switch t.Coverage {
	case partitioninfo.CoverageCurrentMissing:
		return partStatus{Label: "Current period missing", Severity: kit.TagDanger, Attention: true}
	case partitioninfo.CoverageNextMissing:
		return partStatus{Label: "Next period missing", Severity: kit.TagWarn, Attention: true}
	case partitioninfo.CoverageUnknown:
		if t.DetachPending == 0 && t.IndexProblems == 0 && (t.Pass == nil || t.Pass.OK) {
			return partStatus{Label: "Not assessed", Severity: kit.TagSecondary}
		}
	case partitioninfo.CoverageOK:
	}
	if t.DetachPending > 0 {
		return partStatus{Label: "Detach pending", Severity: kit.TagWarn, Attention: true}
	}
	if t.IndexProblems > 0 {
		return partStatus{Label: "Index problem", Severity: kit.TagWarn, Attention: true}
	}
	if t.Pass != nil && !t.Pass.OK {
		return partStatus{Label: "Last pass failed", Severity: kit.TagWarn, Attention: true}
	}
	return partStatus{Label: "OK", Severity: kit.TagSuccess}
}

func partCovers(from, to *time.Time) string {
	if from == nil || to == nil {
		return ""
	}
	return partDay(from) + " to " + partDay(to)
}

// partRows is the estimate as text: unknown until a partition is analysed, and a floor when only
// some were.
func partRows(n int64, known bool) string {
	switch {
	case known:
		return thousands(n)
	case n > 0:
		return "at least " + thousands(n)
	}
	return "unknown"
}

// byteSize is a size in binary units, one decimal from KiB up.
func byteSize(n int64) string {
	const unit = 1024
	if n < unit {
		return strconv.FormatInt(n, 10) + " B"
	}
	f, exp := float64(n), 0
	for f >= unit && exp < 5 {
		f /= unit
		exp++
	}
	return fmt.Sprintf("%.1f %ciB", f, "KMGTP"[exp-1])
}

// partDay is a bound in UTC: the date when it falls on midnight, as a bound created in a UTC
// session does, and the date and time when it does not (a partition created in a session of another
// time zone starts at that zone's midnight, and the page must not hide it).
func partDay(t *time.Time) string {
	if t == nil {
		return ""
	}
	u := t.UTC()
	if u.Equal(u.Truncate(24 * time.Hour)) {
		return u.Format(time.DateOnly)
	}
	return u.Format("2006-01-02 15:04")
}

// partTick is how often the manager runs, in the largest whole unit.
func partTick(seconds int) string {
	d := time.Duration(seconds) * time.Second
	switch {
	case d >= time.Hour && d%time.Hour == 0:
		return plural(int(d/time.Hour), "hour")
	case d >= time.Minute && d%time.Minute == 0:
		return plural(int(d/time.Minute), "minute")
	}
	return plural(seconds, "second")
}

// ── detail ─────────────────────────────────────────────────────────────

type partDetail struct {
	partRow
	KeyDef                   string
	HasDefault               bool
	Tick                     string
	PartList                 []partPartition
	Indexes                  []partIndex
	ChildProblems            []partitioninfo.ChildIndexProblem
	PassCreated, PassDropped int
}

type partPartition struct {
	Name, From, To, Position string
	Severity                 kit.TagSeverity
	Rows, Heap, Indexes      string
	Total, Due               string
	Detach                   bool
	Sub                      bool
	RawBound                 string
}

type partIndex struct {
	Name     string
	Valid    bool
	Attached string
	OK       bool
}

func (d partDetail) drawerProps() kit.DrawerProps {
	return kit.DrawerProps{ID: partDrawerID, Signal: partDrawerSig, Label: "Partitioned table", Size: kit.DrawerWide, Title: d.Name, Subtitle: d.KeyDef}
}

func positionSeverity(p partitioninfo.Position) kit.TagSeverity {
	switch p {
	case partitioninfo.PositionCurrent:
		return kit.TagSuccess
	case partitioninfo.PositionFuture:
		return kit.TagInfo
	case partitioninfo.PositionPast, partitioninfo.PositionDefault, partitioninfo.PositionUnknown:
	}
	return kit.TagSecondary
}

func toPartDetail(d *partitioninfo.TableDetail) partDetail {
	out := partDetail{partRow: toPartRow(&d.Table), KeyDef: d.KeyDef, HasDefault: d.HasDefault, ChildProblems: d.ChildProblems}
	if p := d.Pass; p != nil {
		out.Tick = partTick(p.TickSeconds)
		out.PassCreated, out.PassDropped = p.Created, p.Dropped
	}
	for i := range d.PartitionList {
		p := &d.PartitionList[i]
		from := partDay(p.From)
		if p.FromUnbounded {
			from = "MINVALUE"
		}
		to := partDay(p.To)
		if p.ToUnbounded {
			to = "MAXVALUE"
		}
		pp := partPartition{
			Name: p.Name, From: from, To: to, Position: string(p.Position), Severity: positionSeverity(p.Position),
			Rows: partRows(p.EstRows, p.RowsKnown), Heap: byteSize(p.HeapBytes), Indexes: byteSize(p.IndexBytes), Total: byteSize(p.TotalBytes),
			Due: partDay(p.DueToDrop), Detach: p.DetachPending, Sub: p.SubPartitioned,
		}
		if p.From == nil && p.To == nil {
			pp.RawBound = p.RawBound
		}
		out.PartList = append(out.PartList, pp)
	}
	for _, ix := range d.Indexes {
		out.Indexes = append(out.Indexes, partIndex{
			Name: ix.Name, Valid: ix.Valid, OK: ix.OK(), Attached: fmt.Sprintf("%d of %d", ix.Attached, ix.Partitions),
		})
	}
	return out
}

func (h *Partitions) detail(w http.ResponseWriter, r *http.Request) {
	ctx := r.Context()
	if err := auth.RequireAnchor(auth.FromContext(ctx)); err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	name := chi.URLParam(r, "table")
	if !partTableName.MatchString(name) {
		h.Shell.Fail(w, r, httperror.NotFound("PartitionedTable", name))
		return
	}
	if ds.IsDatastar(r) {
		found, err := h.Reader.Table(ctx, name, h.now())
		if err != nil {
			h.Shell.Fail(w, r, usecase.Internal("REPO", "reading the partitions failed", err))
			return
		}
		if found == nil {
			h.Shell.Fail(w, r, httperror.NotFound("PartitionedTable", name))
			return
		}
		d := toPartDetail(found)
		sse := ds.NewSSE(w, r)
		if err := errors.Join(
			sse.Patch(partDrawerContent(d), ds.Inner("#"+partDrawerID)),
			sse.PatchSignals(map[string]any{partDrawerSig: d.Name}),
			sse.Focus(partDrawerID+"-title"),
		); err != nil {
			slog.DebugContext(ctx, "ui: partition drawer patch not delivered", "err", err)
		}
		return
	}
	if snap, ok := h.Reader.(partitionSnapshotReader); ok {
		all, err := snap.AllDetails(ctx, h.now())
		if err != nil {
			h.Shell.Fail(w, r, usecase.Internal("REPO", "reading the partitions failed", err))
			return
		}
		var found *partitioninfo.TableDetail
		tables := make([]partitioninfo.Table, len(all))
		for i := range all {
			tables[i] = all[i].Table
			if all[i].Name == name {
				found = &all[i]
			}
		}
		if found == nil {
			h.Shell.Fail(w, r, httperror.NotFound("PartitionedTable", name))
			return
		}
		d := toPartDetail(found)
		view := buildPartitionsView(tables)
		view.Drawer = &d
		h.renderPage(w, r, view)
		return
	}
	found, err := h.Reader.Table(ctx, name, h.now())
	if err != nil {
		h.Shell.Fail(w, r, usecase.Internal("REPO", "reading the partitions failed", err))
		return
	}
	if found == nil {
		h.Shell.Fail(w, r, httperror.NotFound("PartitionedTable", name))
		return
	}
	d := toPartDetail(found)
	view, err := h.listView(ctx)
	if err != nil {
		h.Shell.Fail(w, r, err)
		return
	}
	view.Drawer = &d
	h.renderPage(w, r, view)
}

func (v partitionsView) signals() string {
	sel := ""
	if v.Drawer != nil {
		sel = v.Drawer.Name // matched partTableName: no quote can occur
	}
	return "{" + partDrawerSig + ": '" + sel + "'}"
}

// attentionText names the tables that need action.
func (v partitionsView) attentionText() string {
	return "These tables need attention: " + strings.Join(v.Attention, ", ") + "."
}

// childIndexProblem says what is wrong with a partition's own index.
func childIndexProblem(valid, ready, attached bool) string {
	var what []string
	if !valid {
		what = append(what, "invalid")
	}
	if !ready {
		what = append(what, "not ready")
	}
	if !attached {
		what = append(what, "not attached to an index of the parent table")
	}
	return strings.Join(what, ", ")
}
