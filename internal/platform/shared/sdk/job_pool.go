package sdk

import (
	"context"
	"fmt"
	"strings"

	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchjob"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/dispatchpool"
	"github.com/flowcatalyst/flowcatalyst-go/internal/platform/shared/httperror"
	"github.com/flowcatalyst/go-sdk/usecase"
)

// jobPools refuses a job that names an ARCHIVED dispatch pool (owner ruling
// 2026-11-09: an archived pool takes no new jobs). A SUSPENDED pool is
// accepted — its jobs wait until it is resumed — and an id that names no pool
// is passed through as before. One lookup per distinct pool id per request.
type jobPools struct {
	repo  *dispatchpool.Repository
	cache map[string]*dispatchpool.DispatchPool
	// byCode memoises resolveCode: "<client id>\x00<code>" → pool id ("" none).
	byCode map[string]string
}

func (s *DispatchJobsBatchState) newJobPools() *jobPools {
	return &jobPools{repo: s.Pools, cache: map[string]*dispatchpool.DispatchPool{}, byCode: map[string]string{}}
}

// resolveCode sets j's pool from code (blank = none) when j names no pool id:
// the pool of that code belonging to j's client, else the platform-wide pool
// of that code. An explicit dispatchPoolId wins and code is ignored. A code
// that resolves to nothing is 400 DISPATCH_POOL_NOT_FOUND. j's client must be
// final. check (archived pools) still applies afterwards.
func (p *jobPools) resolveCode(ctx context.Context, j *dispatchjob.DispatchJob, code *string) error {
	c := NonBlank(code)
	if c == nil || (j.DispatchPoolID != nil && *j.DispatchPoolID != "") {
		return nil
	}
	want := strings.TrimSpace(*c)
	client := ""
	if j.ClientID != nil {
		client = *j.ClientID
	}
	key := client + "\x00" + want
	id, seen := p.byCode[key]
	if !seen {
		if p.repo != nil {
			var found *dispatchpool.DispatchPool
			var err error
			if j.ClientID != nil {
				if found, err = p.repo.FindByCode(ctx, want, j.ClientID); err != nil {
					return usecase.Internal("REPO", "dispatch pool lookup failed", err)
				}
			}
			if found == nil {
				if found, err = p.repo.FindByCode(ctx, want, nil); err != nil {
					return usecase.Internal("REPO", "dispatch pool lookup failed", err)
				}
			}
			if found != nil {
				id = found.ID
				p.cache[id] = found
			}
		}
		p.byCode[key] = id
	}
	if id == "" {
		return httperror.BadRequest("DISPATCH_POOL_NOT_FOUND", "Dispatch pool not found: "+want)
	}
	j.DispatchPoolID = &id
	return nil
}

// check returns 409 POOL_ARCHIVED when j names an archived pool. A nil
// repository checks nothing.
func (p *jobPools) check(ctx context.Context, j *dispatchjob.DispatchJob) error {
	if p.repo == nil || j.DispatchPoolID == nil || *j.DispatchPoolID == "" {
		return nil
	}
	id := *j.DispatchPoolID
	pool, seen := p.cache[id]
	if !seen {
		var err error
		if pool, err = p.repo.FindByID(ctx, id); err != nil {
			return usecase.Internal("REPO", "dispatch pool lookup failed", err)
		}
		p.cache[id] = pool
	}
	if pool != nil && pool.Status == dispatchpool.StatusArchived {
		return usecase.Conflict("POOL_ARCHIVED",
			fmt.Sprintf("dispatch pool %s (%s) is archived and takes no new jobs", pool.Code, id))
	}
	return nil
}
