package storage

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Limits of one copy. They also end the walk when links form a circle.
const (
	maxCopyEntries = 100_000
	maxCopyDepth   = 64
)

// CopyOptions tune Copy.
type CopyOptions struct {
	// Replace allows overwriting existing files. Without it one existing file
	// stops the whole copy before anything is written.
	Replace bool
	// ImplicitDirs is set for targets such as S3 where a directory exists as
	// soon as it holds a file: only empty ones are created.
	ImplicitDirs bool
	// Progress, when not nil, is told the files done of all, the current file
	// and how many of its bytes are read.
	Progress func(done, files int, file string, read, size int64)
}

type copyItem struct {
	// from is the path in the source, to the path in the target.
	from, to string
}

type copyPlan struct {
	// dirs in the order to create them, parents first.
	dirs  []string
	files []copyItem
}

// Stat finds the entry at p by listing its parent; the root is a directory.
func Stat(ctx context.Context, fs FS, p string) (Entry, error) {
	if p == "" {
		return Entry{Dir: true}, nil
	}
	entries, err := fs.List(ctx, Parent(p))
	if err != nil {
		return Entry{}, err
	}
	for _, entry := range entries {
		if entry.Name == Base(p) {
			return entry, nil
		}
	}
	return Entry{}, ErrNotFound
}

// Copy copies the file or directory source into the directory dir of dst, which
// is created when missing. A directory arrives as a directory of the same name;
// the content of the root arrives directly in dir. The source is read
// completely before the first write, so a target inside it does not recurse.
func Copy(ctx context.Context, src FS, source string, dst FS, dir string, options CopyOptions) error {
	plan, err := planCopy(ctx, src, source, dir, options.ImplicitDirs)
	if err != nil {
		return err
	}
	mkdirs, err := checkTarget(ctx, dst, dir, plan, options)
	if err != nil {
		return err
	}
	for _, d := range mkdirs {
		if err := dst.Mkdir(ctx, d); err != nil && !errors.Is(err, ErrExists) {
			return fmt.Errorf("create %q: %w", d, err)
		}
	}
	for done, item := range plan.files {
		if err := ctx.Err(); err != nil {
			return err
		}
		if err := copyFile(ctx, src, dst, item, options, done, len(plan.files)); err != nil {
			return fmt.Errorf("%d of %d files copied, then %q: %w", done, len(plan.files), item.from, err)
		}
	}
	if options.Progress != nil {
		options.Progress(len(plan.files), len(plan.files), "", 0, 0)
	}
	return nil
}

// planCopy walks the source.
func planCopy(ctx context.Context, src FS, source, dir string, implicitDirs bool) (copyPlan, error) {
	var plan copyPlan
	entry, err := Stat(ctx, src, source)
	if err != nil {
		return plan, fmt.Errorf("%q: %w", source, err)
	}
	if !entry.Dir {
		if err := ValidName(entry.Name); err != nil {
			return plan, fmt.Errorf("%w: the file name %q", err, entry.Name)
		}
		plan.files = []copyItem{{from: source, to: Join(dir, entry.Name)}}
		return plan, nil
	}

	var walk func(from, to string, depth int) error
	walk = func(from, to string, depth int) error {
		if depth > maxCopyDepth {
			return fmt.Errorf("%w: folders nested deeper than %d (a link in a circle?)", ErrUnsupported, maxCopyDepth)
		}
		entries, err := src.List(ctx, from)
		if err != nil {
			return fmt.Errorf("list %q: %w", from, err)
		}
		if implicitDirs && len(entries) == 0 && to != dir {
			plan.dirs = append(plan.dirs, to)
		}
		for _, child := range entries {
			// Object keys may hold anything; "..", say, must not reach a
			// file system.
			if err := ValidName(child.Name); err != nil {
				return fmt.Errorf("%w: the name %q in %q", err, child.Name, from)
			}
			if len(plan.files)+len(plan.dirs) >= maxCopyEntries {
				return fmt.Errorf("%w: more than %d entries", ErrUnsupported, maxCopyEntries)
			}
			childFrom, childTo := Join(from, child.Name), Join(to, child.Name)
			if !child.Dir {
				plan.files = append(plan.files, copyItem{from: childFrom, to: childTo})
				continue
			}
			if !implicitDirs {
				plan.dirs = append(plan.dirs, childTo)
			}
			if err := walk(childFrom, childTo, depth+1); err != nil {
				return err
			}
		}
		return nil
	}

	to := dir
	if source != "" {
		if err := ValidName(entry.Name); err != nil {
			return plan, fmt.Errorf("%w: the folder name %q", err, entry.Name)
		}
		to = Join(dir, entry.Name)
		if !implicitDirs {
			plan.dirs = append(plan.dirs, to)
		}
	}
	return plan, walk(source, to, 0)
}

// checkTarget compares the plan with what is there and returns the directories
// to create. Nothing is written yet.
func checkTarget(ctx context.Context, dst FS, dir string, plan copyPlan, options CopyOptions) ([]string, error) {
	listings := map[string]map[string]bool{} // directory -> name -> is a directory
	lookup := func(p string) (isDir, found bool, err error) {
		parent := Parent(p)
		names, listed := listings[parent]
		if !listed {
			entries, err := dst.List(ctx, parent)
			if err != nil && !errors.Is(err, ErrNotFound) {
				return false, false, fmt.Errorf("list %q: %w", parent, err)
			}
			names = make(map[string]bool, len(entries))
			for _, entry := range entries {
				names[entry.Name] = names[entry.Name] || entry.Dir
			}
			listings[parent] = names
		}
		isDir, found = names[Base(p)]
		return isDir, found, nil
	}

	var mkdirs []string
	wantDir := func(p string, create bool) error {
		isDir, found, err := lookup(p)
		switch {
		case err != nil:
			return err
		case found && !isDir:
			return fmt.Errorf("%w: %q is a file, a folder is needed there", ErrExists, p)
		case !found && create:
			mkdirs = append(mkdirs, p)
		}
		return nil
	}
	if dir != "" {
		parts := strings.Split(dir, "/")
		for i := range parts {
			if err := wantDir(strings.Join(parts[:i+1], "/"), !options.ImplicitDirs); err != nil {
				return nil, err
			}
		}
	}
	for _, d := range plan.dirs {
		if err := wantDir(d, true); err != nil {
			return nil, err
		}
	}

	var taken []string
	for _, item := range plan.files {
		isDir, found, err := lookup(item.to)
		switch {
		case err != nil:
			return nil, err
		case found && isDir:
			return nil, fmt.Errorf("%w: %q is a folder, a file is needed there", ErrExists, item.to)
		case found && !options.Replace:
			taken = append(taken, item.to)
		}
	}
	if len(taken) > 0 {
		shown := strings.Join(taken[:min(len(taken), 3)], ", ")
		if len(taken) > 3 {
			shown += ", …"
		}
		return nil, fmt.Errorf("%w: %d file(s), nothing was copied: %s", ErrExists, len(taken), shown)
	}
	return mkdirs, nil
}

// copyFile streams one file. The reading side runs on its own, so that a source
// with a faster io.WriterTo (SFTP reads in parallel) can use it.
func copyFile(ctx context.Context, src, dst FS, item copyItem, options CopyOptions, done, files int) error {
	source, size, err := src.Open(ctx, item.from)
	if err != nil {
		return err
	}
	defer func() { _ = source.Close() }()

	reader, writer := io.Pipe()
	finished := make(chan struct{})
	go func() {
		defer close(finished)
		counter := &progressWriter{ctx: ctx, w: writer, report: func(read int64) {
			if options.Progress != nil {
				options.Progress(done, files, item.from, read, size)
			}
		}}
		counter.report(0)
		_, err := io.Copy(counter, source)
		if err == nil && size >= 0 && counter.total != size {
			// A source cut short must not replace a good file.
			err = io.ErrUnexpectedEOF
		}
		_ = writer.CloseWithError(err)
	}()
	err = dst.Put(ctx, item.to, reader, size, options.Replace)
	_ = reader.Close() // ends the reading side if Put gave up early
	<-finished
	return err
}

// progressWriter counts, reports about every MiB and stops with its context.
type progressWriter struct {
	ctx             context.Context
	w               io.Writer
	report          func(read int64)
	total, reported int64
}

func (p *progressWriter) Write(data []byte) (int, error) {
	if err := p.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := p.w.Write(data)
	p.total += int64(n)
	if p.total-p.reported >= 1<<20 {
		p.reported = p.total
		p.report(p.total)
	}
	return n, err
}
