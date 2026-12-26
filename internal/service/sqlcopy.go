package service

import (
	"context"
	"fmt"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
)

// SQLCopyRequest describes copying a table, or with an empty Table a schema,
// into a connection of the same kind.
type SQLCopyRequest struct {
	SourceConn, Schema, Table string
	DestConn                  string
	// DestSchema names the target database where it may differ (MySQL,
	// MariaDB); empty keeps the name.
	DestSchema string
	// Replace allows replacing tables and views of the target.
	Replace bool
	// Owner is the user id the task is recorded for.
	Owner string
}

// CanCopySQL reports whether tables of this kind of connection can be copied.
func CanCopySQL(kind string) bool {
	switch kind {
	case config.KindPostgres, config.KindSQLite, config.KindMSSQL, config.KindMySQL, config.KindMariaDB:
		return true
	}
	return false
}

func (r SQLCopyRequest) scope() sqldb.CopyScope {
	return sqldb.CopyScope{Schema: r.Schema, Table: r.Table, Target: r.DestSchema}
}

func (p *Pool) sqlCopyEnds(ctx context.Context, request SQLCopyRequest) (source, target *sqldb.DB, err error) {
	if err := p.mayWrite(request.DestConn); err != nil {
		return nil, nil, err
	}
	from, to := p.connection(request.SourceConn), p.connection(request.DestConn)
	if !CanCopySQL(from.EffectiveKind()) || from.EffectiveKind() != to.EffectiveKind() {
		return nil, nil, fmt.Errorf("%w: choose a target of the same kind as the source", ErrWrongKind)
	}
	if source, err = p.sqlDB(ctx, request.SourceConn); err != nil {
		return nil, nil, err
	}
	target, err = p.sqlDB(ctx, request.DestConn)
	return source, target, err
}

// PlanSQLCopy rehearses a copy and says what it would do. Nothing changes.
func (p *Pool) PlanSQLCopy(ctx context.Context, request SQLCopyRequest) (sqldb.CopyPlan, error) {
	if request.DestSchema != "" {
		if err := ValidateDatabaseName(request.DestSchema); err != nil {
			return sqldb.CopyPlan{}, err
		}
	}
	source, target, err := p.sqlCopyEnds(ctx, request)
	if err != nil {
		return sqldb.CopyPlan{}, err
	}
	plan, err := sqldb.Copy(ctx, source, target, request.scope(), sqldb.CopyOptions{DryRun: true})
	if err == nil && len(plan.Replace) > 0 && p.noDeletes.Load() {
		plan.Blockers = append(plan.Blockers, "the target would be replaced, which no-delete mode does not permit")
	}
	return plan, err
}

// StartSQLCopy copies in the background. The returned id identifies the task
// in Tasks, which counts tables.
func (p *Pool) StartSQLCopy(ctx context.Context, request SQLCopyRequest) (int, error) {
	if request.DestSchema != "" {
		if err := ValidateDatabaseName(request.DestSchema); err != nil {
			return 0, err
		}
	}
	source, target, err := p.sqlCopyEnds(ctx, request)
	if err != nil {
		return 0, err
	}
	what := request.Schema
	if request.Table != "" {
		what += "." + request.Table
	}
	replace := request.Replace && !p.noDeletes.Load()
	// Counted under the lock Close takes, see StartCopy.
	p.mu.Lock()
	if p.closed {
		p.mu.Unlock()
		return 0, ErrPoolClosed
	}
	p.workers.Add(1)
	p.mu.Unlock()
	id, _ := p.tasks.Start(fmt.Sprintf("Copy %s:%s to %s", p.ConnectionName(request.SourceConn), what, p.ConnectionName(request.DestConn)))
	p.tasks.SetOwner(id, request.Owner)
	taskCtx, cancel := context.WithCancel(p.background)
	p.tasks.RegisterCancel(id, cancel)
	go func() {
		defer p.workers.Done()
		defer cancel()
		_, err := sqldb.Copy(taskCtx, source, target, request.scope(), sqldb.CopyOptions{
			Replace: replace,
			Progress: func(done, tables int, table string, rows int64) {
				detail := ""
				if table != "" {
					detail = fmt.Sprintf("%s, %d rows", table, rows)
				}
				p.tasks.Update(id, detail, int64(done), int64(tables))
			},
		})
		p.tasks.Finish(id, err)
	}()
	return id, nil
}
