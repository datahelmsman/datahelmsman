package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"slices"
	"strings"
	"unicode/utf8"

	"go.mongodb.org/mongo-driver/v2/bson"

	"github.com/datahelmsman/datahelmsman/internal/config"
	"github.com/datahelmsman/datahelmsman/internal/sqldb"
	"github.com/datahelmsman/datahelmsman/internal/storage"
)

// Limits of what one agent call returns or takes.
const (
	agentDefaultRows = 50
	agentMaxRows     = 200
	agentMaxEntries  = 500
	agentMaxBytes    = 256 << 10 // records of one page, or one file
	agentMaxCell     = 4 << 10   // one value within a page
	agentMaxWrite    = 1 << 20
)

var (
	// ErrAgentAccess reports a change on a source agents may only read.
	ErrAgentAccess = errors.New("agents may only read this source")
	// ErrAgentForbidden reports an operation agents are never allowed.
	ErrAgentForbidden = errors.New("agents are not permitted to do this")
	// ErrAgentRequest reports a call that is missing something or does not fit
	// the kind of source.
	ErrAgentRequest = errors.New("invalid request")
)

func agentRequest(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrAgentRequest, fmt.Sprintf(format, args...))
}

// Agent is what an agent acting for a user may do with the pool. It offers
// single records and files only: there is no way through it to drop or empty a
// database, schema, table or collection, or to remove a bucket or folder. The
// access level of the connection applies, and on top of it the read-only and
// no-delete modes. Every call is logged.
type Agent struct {
	pool *Pool
	user Principal
}

// Agent returns the operations for agents of the principal.
func (p *Pool) Agent(pr Principal) *Agent {
	// An agent gets no administrator rights.
	return &Agent{pool: p, user: Principal{ID: pr.ID}}
}

// AgentSource is a connection an agent may use. It carries no address and no
// credentials.
type AgentSource struct {
	ID     string `json:"id"`
	Name   string `json:"name"`
	Kind   string `json:"kind"`
	Access string `json:"access"`
	// Path describes what the parts of a path mean for this kind.
	Path string `json:"path"`
}

// agentPath says which kinds agents can work with, and how they are addressed.
func agentPath(kind string) (string, bool) {
	switch {
	case kind == config.KindMongo:
		return "[database, collection]", true
	case kind == config.KindPostgres, kind == config.KindMySQL, kind == config.KindMariaDB, kind == config.KindMSSQL, kind == config.KindSQLite:
		return "[schema, table]", true
	case config.IsStorage(kind):
		return "[folder, ..., file]", true
	case config.IsKV(kind):
		return "read and write: [key]; list: [prefix]", true
	}
	return "", false
}

func (a *Agent) source(c config.Connection) AgentSource {
	access := c.Agent
	if access == config.AgentWrite && a.pool.readOnly(c.ID) {
		access = config.AgentRead
	}
	path, _ := agentPath(c.EffectiveKind())
	return AgentSource{ID: c.ID, Name: c.Name, Kind: c.EffectiveKind(), Access: access, Path: path}
}

// open lists the connections the agent may at least read.
func (a *Agent) open() []config.Connection {
	var open []config.Connection
	for _, view := range a.pool.VisibleConnections(a.user) {
		if _, supported := agentPath(view.EffectiveKind()); supported && (view.Agent == config.AgentRead || view.Agent == config.AgentWrite) {
			open = append(open, view.Connection)
		}
	}
	return open
}

// Sources lists what the agent may use.
func (a *Agent) Sources() []AgentSource {
	sources := []AgentSource{}
	for _, c := range a.open() {
		sources = append(sources, a.source(c))
	}
	a.log("sources", "", nil, nil)
	return sources
}

// find resolves a source by id or name. A connection that is closed to agents
// is reported like one that does not exist.
func (a *Agent) find(name string) (config.Connection, error) {
	open := a.open()
	var found []config.Connection
	for _, c := range open {
		if c.ID == name {
			return c, nil
		}
		if c.Name == name {
			found = append(found, c)
		}
	}
	switch len(found) {
	case 1:
		return found[0], nil
	case 0:
		return config.Connection{}, fmt.Errorf("%w: %q", ErrUnknownConnection, name)
	}
	return config.Connection{}, agentRequest("several sources are named %q, use the id", name)
}

// writable is find for operations that change data.
func (a *Agent) writable(name string) (config.Connection, error) {
	c, err := a.find(name)
	if err != nil {
		return c, err
	}
	if c.Agent != config.AgentWrite {
		return c, fmt.Errorf("%w: %q", ErrAgentAccess, c.Name)
	}
	return c, a.pool.mayWrite(c.ID)
}

func (a *Agent) log(operation, source string, path []string, err error) {
	attrs := []any{"user", a.user.ID, "operation", operation}
	if source != "" {
		attrs = append(attrs, "source", source, "path", strings.Join(path, "/"))
	}
	if err != nil {
		slog.Warn("agent call refused or failed", append(attrs, "error", err)...)
		return
	}
	slog.Info("agent call", attrs...)
}

// AgentList is one level below a path.
type AgentList struct {
	Entries []AgentEntry `json:"entries"`
	// More is set when there are entries that were left out.
	More bool `json:"more,omitempty"`
}

// AgentEntry is a database, collection, schema, table, folder, file or key.
type AgentEntry struct {
	Name string `json:"name"`
	Type string `json:"type"`
	Size int64  `json:"size,omitempty"`
}

// List returns what is directly below path.
func (a *Agent) List(ctx context.Context, source string, path []string) (list AgentList, err error) {
	defer func() { a.log("list", source, path, err) }()
	list.Entries = []AgentEntry{}
	c, err := a.find(source)
	if err != nil {
		return list, err
	}
	add := func(name, kind string, size int64) {
		if len(list.Entries) == agentMaxEntries {
			list.More = true
			return
		}
		list.Entries = append(list.Entries, AgentEntry{Name: name, Type: kind, Size: size})
	}
	p, kind := a.pool, c.EffectiveKind()
	switch {
	case kind == config.KindMongo && len(path) == 0:
		names, err := p.Databases(ctx, c.ID)
		for _, name := range names {
			add(name, "database", 0)
		}
		return list, err
	case kind == config.KindMongo && len(path) == 1:
		names, err := p.Collections(ctx, c.ID, path[0])
		for _, name := range names {
			add(name, "collection", 0)
		}
		return list, err
	case config.IsSQL(kind) && len(path) == 0:
		names, err := p.SQLSchemas(ctx, c.ID)
		for _, name := range names {
			add(name, "schema", 0)
		}
		return list, err
	case config.IsSQL(kind) && len(path) == 1:
		tables, err := p.SQLTables(ctx, c.ID, path[0])
		for _, table := range tables {
			tableKind := table.Kind
			if tableKind == "" {
				tableKind = "table"
				if table.View {
					tableKind = "view"
				}
			}
			add(table.Name, tableKind, 0)
		}
		return list, err
	case config.IsStorage(kind):
		entries, err := p.StorageList(ctx, c.ID, strings.Join(path, "/"))
		for _, entry := range entries {
			if entry.Dir {
				add(entry.Name, "folder", 0)
			} else {
				add(entry.Name, "file", entry.Size)
			}
		}
		return list, err
	case config.IsKV(kind) && len(path) <= 1:
		nodes, truncated, err := p.KVTree(ctx, c.ID, strings.Join(path, ""))
		for _, node := range nodes {
			if node.Key != "" {
				add(node.Key, "key", 0)
			}
			if node.Prefix != "" {
				add(node.Prefix, "prefix", int64(node.Count))
			}
		}
		list.More = list.More || truncated
		return list, err
	}
	return list, agentRequest("there is nothing to list below this path")
}

// AgentStructure describes a table, collection, file or key.
type AgentStructure struct {
	Type    string             `json:"type"`
	Columns []AgentColumn      `json:"columns,omitempty"`
	Keys    []AgentForeignKey  `json:"foreign_keys,omitempty"`
	Indexes []AgentIndexDetail `json:"indexes,omitempty"`
	Size    int64              `json:"size,omitempty"`
	TTL     string             `json:"ttl,omitempty"`
}

// AgentColumn is one column of a table.
type AgentColumn struct {
	Name       string `json:"name"`
	Type       string `json:"type"`
	Nullable   bool   `json:"nullable,omitempty"`
	PrimaryKey int    `json:"primary_key,omitempty"`
	Default    string `json:"default,omitempty"`
}

// AgentForeignKey is a reference to another table.
type AgentForeignKey struct {
	Definition string `json:"definition"`
}

// AgentIndexDetail is one index.
type AgentIndexDetail struct {
	Name       string `json:"name"`
	Definition string `json:"definition"`
}

// Describe returns the structure of what path names.
func (a *Agent) Describe(ctx context.Context, source string, path []string) (structure AgentStructure, err error) {
	defer func() { a.log("describe", source, path, err) }()
	c, err := a.find(source)
	if err != nil {
		return structure, err
	}
	p, kind := a.pool, c.EffectiveKind()
	switch {
	case kind == config.KindMongo && len(path) == 2:
		indexes, err := p.Indexes(ctx, c.ID, path[0], path[1])
		structure.Type = "collection"
		for _, index := range indexes {
			structure.Indexes = append(structure.Indexes, AgentIndexDetail{Name: index.Name, Definition: index.Keys})
		}
		return structure, err
	case config.IsSQL(kind) && len(path) == 2:
		info, err := p.SQLDescribe(ctx, c.ID, path[0], path[1])
		if err != nil {
			return structure, err
		}
		structure.Type = "table"
		if info.Table.View {
			structure.Type = "view"
		}
		for _, column := range info.Columns {
			out := AgentColumn{Name: column.Name, Type: column.Type, Nullable: column.Nullable, PrimaryKey: column.PK}
			if column.Default != nil {
				out.Default = *column.Default
			}
			structure.Columns = append(structure.Columns, out)
		}
		for _, key := range info.ForeignKeys {
			structure.Keys = append(structure.Keys, AgentForeignKey{Definition: key.Definition})
		}
		for _, index := range info.Indexes {
			structure.Indexes = append(structure.Indexes, AgentIndexDetail{Name: index.Name, Definition: index.Definition})
		}
		return structure, nil
	case config.IsStorage(kind):
		fs, err := p.storageFS(ctx, c.ID)
		if err != nil {
			return structure, err
		}
		file, err := storagePath(strings.Join(path, "/"))
		if err != nil {
			return structure, err
		}
		entry, err := storage.Stat(ctx, fs, file)
		if err != nil {
			return structure, storageErr(err)
		}
		structure.Type, structure.Size = "file", entry.Size
		if entry.Dir {
			structure.Type, structure.Size = "folder", 0
		}
		return structure, nil
	case config.IsKV(kind) && len(path) == 1:
		value, err := p.KVGet(ctx, c.ID, path[0])
		structure.Type, structure.Size = value.Type, value.Size
		if value.TTL > 0 {
			structure.TTL = value.TTL.String()
		}
		return structure, err
	}
	return structure, agentRequest("there is nothing to describe at this path")
}

// AgentReadRequest selects what Read returns. Key or ID pick one record, which
// then comes with the revision a change needs; the rest selects a page.
type AgentReadRequest struct {
	Source string
	Path   []string
	// Key is the primary key of one SQL row.
	Key map[string]string
	// ID is the _id of one document.
	ID string
	// Filter is a MongoDB filter document, or the condition of a SQL WHERE.
	Filter string
	// Sort is a MongoDB sort document, or the list of a SQL ORDER BY.
	Sort          string
	Limit, Offset int
}

// AgentData is what Read returns; which fields are set depends on the kind.
type AgentData struct {
	// Rows are SQL rows by column name; null is SQL NULL.
	Rows []map[string]*string `json:"rows,omitempty"`
	// PrimaryKey names the columns that address a row.
	PrimaryKey []string `json:"primary_key,omitempty"`
	// Documents are in mongo-shell syntax or Canonical Extended JSON.
	Documents []AgentDocument `json:"documents,omitempty"`
	// Content is a file or a key's value.
	Content *string     `json:"content,omitempty"`
	Items   []string    `json:"items,omitempty"`
	Pairs   [][2]string `json:"pairs,omitempty"`
	// Type of a key.
	Type  string `json:"type,omitempty"`
	Total int64  `json:"total,omitempty"`
	// Revision identifies the version that was read; a change needs it.
	Revision string `json:"revision,omitempty"`
	// Truncated tells that values were cut, More that records were left out.
	Truncated bool `json:"truncated,omitempty"`
	More      bool `json:"more,omitempty"`
}

// AgentDocument is one document.
type AgentDocument struct {
	ID   string `json:"id"`
	Text string `json:"text"`
}

// contentRevision identifies the content of a file or string value.
func contentRevision(content string) string {
	sum := sha256.Sum256([]byte(content))
	return hex.EncodeToString(sum[:])
}

// cut shortens a value to at most size bytes without splitting a character.
func cut(value string, size int) (string, bool) {
	if len(value) <= size {
		return value, false
	}
	for size > 0 && !utf8.RuneStart(value[size]) {
		size--
	}
	return value[:size], true
}

// Read returns records, a file or a value.
func (a *Agent) Read(ctx context.Context, request AgentReadRequest) (data AgentData, err error) {
	defer func() { a.log("read", request.Source, request.Path, err) }()
	c, err := a.find(request.Source)
	if err != nil {
		return data, err
	}
	limit := request.Limit
	if limit <= 0 {
		limit = agentDefaultRows
	}
	limit = min(limit, agentMaxRows)
	kind, path := c.EffectiveKind(), request.Path
	switch {
	case kind == config.KindMongo && len(path) == 2:
		return a.readDocuments(ctx, c.ID, request, limit)
	case config.IsSQL(kind) && len(path) == 2:
		if len(request.Key) > 0 {
			return a.readRow(ctx, c.ID, path, request.Key)
		}
		return a.readRows(ctx, c.ID, request, limit)
	case config.IsStorage(kind) && len(path) > 0:
		return a.readFile(ctx, c.ID, strings.Join(path, "/"))
	case config.IsKV(kind) && len(path) == 1:
		value, err := a.pool.KVGet(ctx, c.ID, path[0])
		if err != nil {
			return data, err
		}
		data.Type, data.Total, data.Truncated = value.Type, value.Size, value.Truncated
		if value.Type == "string" {
			if value.Binary {
				return data, agentRequest("the value is binary")
			}
			text, shortened := cut(value.String, agentMaxBytes)
			data.Content, data.Truncated = &text, data.Truncated || shortened
			if !data.Truncated {
				data.Revision = contentRevision(text)
			}
			return data, nil
		}
		budget := agentMaxBytes
		for _, item := range value.Items {
			if budget -= len(item); budget < 0 {
				data.More = true
				break
			}
			data.Items = append(data.Items, item)
		}
		for _, pair := range value.Pairs {
			if budget -= len(pair[0]) + len(pair[1]); budget < 0 {
				data.More = true
				break
			}
			data.Pairs = append(data.Pairs, pair)
		}
		return data, nil
	}
	return data, agentRequest("there is nothing to read at this path")
}

func (a *Agent) readDocuments(ctx context.Context, conn string, request AgentReadRequest, limit int) (data AgentData, err error) {
	database, collection := request.Path[0], request.Path[1]
	var documents []bson.Raw
	if request.ID != "" {
		document, err := a.pool.Document(ctx, conn, database, collection, request.ID)
		if err != nil {
			return data, err
		}
		documents = []bson.Raw{document}
	} else {
		result, err := a.pool.Documents(ctx, conn, database, collection, DocumentsRequest{
			Query: request.Filter, Order: request.Sort, Skip: int64(max(request.Offset, 0)),
		})
		if err != nil {
			return data, err
		}
		documents, data.Total = result.Items, result.Count
		if len(documents) > limit {
			documents = documents[:limit]
		}
	}
	budget := agentMaxBytes
	for _, document := range documents {
		text, _, textErr := EditText(document)
		if textErr != nil && !errors.Is(textErr, ErrNotEditable) {
			return data, textErr
		}
		id, err := DocumentID(document)
		if err != nil {
			return data, err
		}
		shortened := false
		if request.ID == "" {
			text, shortened = cut(text, agentMaxCell*4)
		} else {
			text, shortened = cut(text, agentMaxBytes)
			// A document that cannot be written back exactly gets none.
			if !shortened && textErr == nil {
				data.Revision = Revision(document)
			}
		}
		if budget -= len(text); budget < 0 && len(data.Documents) > 0 {
			break
		}
		data.Truncated = data.Truncated || shortened
		data.Documents = append(data.Documents, AgentDocument{ID: id, Text: text})
	}
	data.More = request.ID == "" && int64(max(request.Offset, 0)+len(data.Documents)) < data.Total
	return data, nil
}

func (a *Agent) readRow(ctx context.Context, conn string, path []string, key map[string]string) (data AgentData, err error) {
	row, err := a.pool.SQLRow(ctx, conn, path[0], path[1], key)
	if err != nil {
		return data, err
	}
	record := map[string]*string{}
	for index, column := range row.Info.Columns {
		cell := row.Cells[index]
		if cell.Null {
			record[column.Name] = nil
			continue
		}
		text, shortened := cut(cell.Text, agentMaxBytes/4)
		data.Truncated = data.Truncated || shortened || cell.Truncated
		record[column.Name] = &text
	}
	for _, column := range row.Info.PrimaryKey() {
		data.PrimaryKey = append(data.PrimaryKey, column.Name)
	}
	data.Rows, data.Revision = []map[string]*string{record}, row.Revision
	return data, nil
}

func (a *Agent) readRows(ctx context.Context, conn string, request AgentReadRequest, limit int) (data AgentData, err error) {
	offset := max(request.Offset, 0)
	result, err := a.pool.SQLRead(ctx, conn, request.Path[0], request.Path[1], sqldb.ReadRequest{
		Where: request.Filter, OrderBy: request.Sort, Limit: limit, Offset: offset,
	})
	if err != nil {
		return data, err
	}
	data.Total = result.Total
	for position := 1; ; position++ {
		index := slices.IndexFunc(result.Columns, func(c sqldb.Column) bool { return c.PK == position })
		if index < 0 {
			break
		}
		data.PrimaryKey = append(data.PrimaryKey, result.Columns[index].Name)
	}
	budget := agentMaxBytes
	for _, row := range result.Rows {
		record := map[string]*string{}
		for index, column := range result.Columns {
			cell := row[index]
			if cell.Null {
				record[column.Name] = nil
				budget -= len(column.Name)
				continue
			}
			text, shortened := cut(cell.Text, agentMaxCell)
			data.Truncated = data.Truncated || shortened || cell.Truncated
			record[column.Name] = &text
			budget -= len(column.Name) + len(text)
		}
		if budget < 0 && len(data.Rows) > 0 {
			break
		}
		data.Rows = append(data.Rows, record)
	}
	data.More = int64(offset+len(data.Rows)) < data.Total
	return data, nil
}

// fileText returns the beginning of a text file and whether that is all of it.
func (a *Agent) fileText(ctx context.Context, conn, file string) (text string, whole bool, err error) {
	reader, _, err := a.pool.StorageOpen(ctx, conn, file)
	if err != nil {
		return "", false, err
	}
	defer func() { _ = reader.Close() }()
	content, err := io.ReadAll(io.LimitReader(reader, agentMaxBytes+1))
	if err != nil {
		return "", false, storageErr(err)
	}
	text, shortened := cut(string(content), agentMaxBytes)
	if !utf8.ValidString(text) || strings.ContainsRune(text, 0) {
		return "", false, agentRequest("the file is not text")
	}
	return text, !shortened, nil
}

func (a *Agent) readFile(ctx context.Context, conn, file string) (data AgentData, err error) {
	text, whole, err := a.fileText(ctx, conn, file)
	if err != nil {
		return data, err
	}
	data.Content, data.Truncated = &text, !whole
	if whole {
		data.Revision = contentRevision(text)
	}
	return data, nil
}

// AgentWriteRequest is the input of Create, Change and Delete.
type AgentWriteRequest struct {
	Source string
	Path   []string
	// Key is the primary key of the SQL row to change or delete.
	Key map[string]string
	// ID is the _id of the document to change or delete.
	ID string
	// Values are the columns of a SQL row; nil is SQL NULL.
	Values map[string]*string
	// Content is a document, a file or a string value.
	Content *string
	// Format of a document: FormatShell (default) or FormatEJSON.
	Format string
	// Folder makes Create add a folder, or in MongoDB a collection.
	Folder bool
	// Revision is what Read returned, for Change.
	Revision string
}

func (r AgentWriteRequest) content() (string, error) {
	if r.Content == nil {
		return "", agentRequest("content is missing")
	}
	if len(*r.Content) > agentMaxWrite {
		return "", agentRequest("content is larger than %d bytes", agentMaxWrite)
	}
	return *r.Content, nil
}

func fieldValues(values map[string]*string) (map[string]sqldb.FieldValue, error) {
	if len(values) == 0 {
		return nil, agentRequest("values are missing")
	}
	size := 0
	fields := make(map[string]sqldb.FieldValue, len(values))
	for name, value := range values {
		if value == nil {
			fields[name] = sqldb.FieldValue{Null: true}
			continue
		}
		size += len(*value)
		fields[name] = sqldb.FieldValue{Text: *value}
	}
	if size > agentMaxWrite {
		return nil, agentRequest("values are larger than %d bytes", agentMaxWrite)
	}
	return fields, nil
}

// Create adds a record, document, file, key, folder or collection. Nothing that
// exists is replaced.
func (a *Agent) Create(ctx context.Context, request AgentWriteRequest) (err error) {
	defer func() { a.log("create", request.Source, request.Path, err) }()
	c, err := a.writable(request.Source)
	if err != nil {
		return err
	}
	p, kind, path := a.pool, c.EffectiveKind(), request.Path
	switch {
	case kind == config.KindMongo && len(path) == 2 && request.Folder:
		return p.CreateCollection(ctx, c.ID, path[0], path[1])
	case kind == config.KindMongo && len(path) == 2:
		content, err := request.content()
		if err != nil {
			return err
		}
		document, err := ParseEdit(content, request.Format)
		if err != nil {
			return err
		}
		client, err := p.writableDocumentClient(ctx, c.ID, path[0], path[1])
		if err != nil {
			return err
		}
		if err := client.InsertOne(ctx, path[0], path[1], document); err != nil {
			return badDocument("%v", err)
		}
		return nil
	case config.IsSQL(kind) && len(path) == 2:
		values, err := fieldValues(request.Values)
		if err != nil {
			return err
		}
		return p.SQLInsert(ctx, c.ID, path[0], path[1], values)
	case config.IsStorage(kind) && len(path) > 0:
		dir, name := strings.Join(path[:len(path)-1], "/"), path[len(path)-1]
		if request.Folder {
			return p.StorageMkdir(ctx, c.ID, dir, name)
		}
		content, err := request.content()
		if err != nil {
			return err
		}
		return p.StoragePut(ctx, c.ID, dir, name, strings.NewReader(content), int64(len(content)), false)
	case config.IsKV(kind) && len(path) == 1:
		content, err := request.content()
		if err != nil {
			return err
		}
		return p.KVCreate(ctx, c.ID, path[0], content, 0)
	}
	return agentRequest("nothing can be created at this path")
}

// Change replaces what Read returned, and only while it still has that
// revision.
func (a *Agent) Change(ctx context.Context, request AgentWriteRequest) (err error) {
	defer func() { a.log("change", request.Source, request.Path, err) }()
	c, err := a.writable(request.Source)
	if err != nil {
		return err
	}
	if request.Revision == "" {
		return agentRequest("revision is missing; read the record first")
	}
	p, kind, path := a.pool, c.EffectiveKind(), request.Path
	switch {
	case kind == config.KindMongo && len(path) == 2:
		content, err := request.content()
		if err != nil {
			return err
		}
		return p.UpdateDocument(ctx, c.ID, path[0], path[1], request.ID, content, request.Format, request.Revision)
	case config.IsSQL(kind) && len(path) == 2:
		values, err := fieldValues(request.Values)
		if err != nil {
			return err
		}
		return p.SQLUpdate(ctx, c.ID, path[0], path[1], request.Key, request.Revision, values)
	case config.IsStorage(kind) && len(path) > 0:
		content, err := request.content()
		if err != nil {
			return err
		}
		old, whole, err := a.fileText(ctx, c.ID, strings.Join(path, "/"))
		if err != nil {
			return err
		}
		if !whole || contentRevision(old) != request.Revision {
			return ErrConflict
		}
		return p.StoragePut(ctx, c.ID, strings.Join(path[:len(path)-1], "/"), path[len(path)-1],
			strings.NewReader(content), int64(len(content)), true)
	case config.IsKV(kind) && len(path) == 1:
		content, err := request.content()
		if err != nil {
			return err
		}
		value, err := p.KVGet(ctx, c.ID, path[0])
		if err != nil {
			return err
		}
		// Only strings: writing one over a hash or list would destroy it.
		if value.Type != "string" || value.Truncated || contentRevision(value.String) != request.Revision {
			return ErrConflict
		}
		client, err := p.kvWrite(ctx, c.ID)
		if err != nil {
			return err
		}
		return kvErr(client.ReplaceString(ctx, path[0], value.String, content))
	}
	return agentRequest("nothing can be changed at this path")
}

// Delete removes one record, document, file or key.
func (a *Agent) Delete(ctx context.Context, request AgentWriteRequest) (err error) {
	defer func() { a.log("delete", request.Source, request.Path, err) }()
	c, err := a.writable(request.Source)
	if err != nil {
		return err
	}
	if err := a.pool.mayDelete(c.ID); err != nil {
		return err
	}
	p, kind, path := a.pool, c.EffectiveKind(), request.Path
	switch {
	case kind == config.KindMongo && len(path) == 2 && request.ID != "":
		return p.DeleteDocument(ctx, c.ID, path[0], path[1], request.ID)
	case config.IsSQL(kind) && len(path) == 2 && len(request.Key) > 0:
		return p.SQLDelete(ctx, c.ID, path[0], path[1], request.Key)
	case config.IsStorage(kind) && len(path) > 0:
		file, err := storagePath(strings.Join(path, "/"))
		if err != nil {
			return err
		}
		fs, err := p.storageWrite(ctx, c.ID)
		if err != nil {
			return err
		}
		entry, err := storage.Stat(ctx, fs, file)
		if err != nil {
			return storageErr(err)
		}
		if entry.Dir {
			return fmt.Errorf("%w: delete a folder or bucket", ErrAgentForbidden)
		}
		return storageErr(fs.RemoveFile(ctx, file))
	case config.IsKV(kind) && len(path) == 1:
		return p.KVDelete(ctx, c.ID, path[0])
	}
	return fmt.Errorf("%w: only single records, documents, files and keys can be deleted", ErrAgentForbidden)
}

// AgentCopyRequest copies from one source to another. Nothing that exists at
// the destination is replaced.
type AgentCopyRequest struct {
	Source string
	Path   []string
	To     string
	// ToPath is [database] for MongoDB, a folder for storages, and for SQL
	// empty or [database] where the server has databases (MySQL, MariaDB).
	ToPath []string
}

// Copy starts copying in the background and returns the id of the task.
func (a *Agent) Copy(ctx context.Context, request AgentCopyRequest) (id int, err error) {
	defer func() {
		a.log("copy", request.Source, request.Path, err)
		a.log("copy to", request.To, request.ToPath, err)
	}()
	from, err := a.find(request.Source)
	if err != nil {
		return 0, err
	}
	to, err := a.writable(request.To)
	if err != nil {
		return 0, err
	}
	p, kind, path := a.pool, from.EffectiveKind(), request.Path
	switch {
	case kind == config.KindMongo && to.EffectiveKind() == kind && (len(path) == 1 || len(path) == 2) && len(request.ToPath) == 1:
		collection := ""
		if len(path) == 2 {
			collection = path[1]
		}
		id, err = p.StartCopy(ctx, CopyRequest{
			SourceConn: from.ID, SourceDB: path[0], Collection: collection,
			DestConn: to.ID, DestDB: request.ToPath[0], Owner: a.user.ID,
		})
	case config.IsSQL(kind) && (len(path) == 1 || len(path) == 2) && len(request.ToPath) <= 1:
		copyRequest := SQLCopyRequest{SourceConn: from.ID, Schema: path[0], DestConn: to.ID, Owner: a.user.ID}
		if len(path) == 2 {
			copyRequest.Table = path[1]
		}
		if len(request.ToPath) == 1 {
			copyRequest.DestSchema = request.ToPath[0]
		}
		// The rehearsal turns what would stop the copy into an answer.
		plan, planErr := p.PlanSQLCopy(ctx, copyRequest)
		switch {
		case planErr != nil:
			return 0, planErr
		case len(plan.Replace) > 0:
			return 0, fmt.Errorf("%w: %v would be replaced", ErrAgentForbidden, plan.Replace)
		case len(plan.Blockers) > 0:
			return 0, agentRequest("%s", strings.Join(plan.Blockers, "; "))
		}
		id, err = p.StartSQLCopy(ctx, copyRequest)
	case config.IsStorage(kind) && config.IsStorage(to.EffectiveKind()):
		id, err = p.StartFileCopy(ctx, FileCopyRequest{
			SourceConn: from.ID, SourcePath: strings.Join(path, "/"),
			DestConn: to.ID, DestDir: strings.Join(request.ToPath, "/"), Owner: a.user.ID,
		})
	default:
		return 0, agentRequest("these two cannot be copied that way")
	}
	if err == nil {
		p.mu.Lock()
		if p.agentTasks == nil {
			p.agentTasks = map[int]string{}
		}
		p.agentTasks[id] = a.user.ID
		p.mu.Unlock()
	}
	return id, err
}

// AgentTask is the state of a copy.
type AgentTask struct {
	ID     int    `json:"id"`
	State  string `json:"state"`
	Detail string `json:"detail,omitempty"`
	Done   int64  `json:"done"`
	Total  int64  `json:"total"`
	Error  string `json:"error,omitempty"`
}

// Task reports a copy the agent started.
func (a *Agent) Task(id int) (AgentTask, error) {
	a.pool.mu.Lock()
	owner, known := a.pool.agentTasks[id]
	a.pool.mu.Unlock()
	if known && owner == a.user.ID {
		for _, task := range a.pool.Tasks(a.user) {
			if task.ID == id {
				return AgentTask{ID: id, State: fmt.Sprint(task.State), Detail: task.Detail, Done: task.Copied, Total: task.Total, Error: task.Err}, nil
			}
		}
	}
	return AgentTask{}, agentRequest("unknown task %d", id)
}
