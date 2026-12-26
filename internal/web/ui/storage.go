package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// StorageRow is one entry of a storage directory.
type StorageRow struct {
	Name, Size, Modified string
	Dir                  bool
	// OpenURL opens a directory or previews a file; DownloadURL is empty for
	// directories. The actions are empty when the change is not allowed.
	OpenURL, DownloadURL       string
	DeleteAction, RenameAction string
	// CopyURL opens the form that copies the entry to another folder.
	CopyURL string
}

// StoragePage is the listing of one directory.
type StoragePage struct {
	Crumbs elem.Node
	// Title is the directory path ("/" for the root); Kind names the storage
	// ("S3", "SFTP").
	Title, Kind string
	Rows        []StorageRow
	// UploadAction and MkdirAction are empty for read-only connections; Path
	// is the directory they act on.
	UploadAction, MkdirAction, Path string
	// Truncated notes a listing cut off at the display limit.
	Truncated bool
	// CopyURL copies the whole directory; empty at the root.
	CopyURL string
}

// StorageBrowser renders a directory with upload, new-folder, rename and
// delete controls. It shows files, never tables or documents.
func StorageBrowser(page StoragePage) elem.Node {
	header := elem.Tr(nil, elem.Th(nil, elem.Text("name")), elem.Th(nil, elem.Text("size")), elem.Th(nil, elem.Text("modified")), elem.Th(nil), elem.Th(nil))
	rows := make([]elem.Node, 0, len(page.Rows))
	for _, row := range page.Rows {
		icon := "text"
		if row.Dir {
			icon = "folder"
		}
		cells := []elem.Node{
			elem.Td(nil, swapLink(row.OpenURL, Labeled(icon, row.Name)...)),
			elem.Td(attrs.Props{attrs.Class: "num"}, elem.Text(row.Size)),
			elem.Td(nil, elem.Text(row.Modified)),
		}
		if row.DownloadURL != "" {
			cells = append(cells, elem.Td(nil, elem.A(attrs.Props{attrs.Href: row.DownloadURL}, elem.Text("Download"))))
		} else {
			cells = append(cells, elem.Td(nil))
		}
		actions := []elem.Node{}
		if row.CopyURL != "" {
			actions = append(actions, swapLink(row.CopyURL, elem.Text("Copy")))
		}
		if row.RenameAction != "" {
			actions = append(actions, actionForm("put", row.RenameAction,
				elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Value: row.Name, attrs.Size: "16", "aria-label": "new name"}),
				elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Rename"))))
		}
		if row.DeleteAction != "" {
			actions = append(actions, DropButton(row.DeleteAction, "Delete", "Delete "+row.Name+"? This cannot be undone."))
		}
		cells = append(cells, elem.Td(attrs.Props{attrs.Class: "row-actions"}, actions...))
		rows = append(rows, elem.Tr(nil, cells...))
	}
	children := []elem.Node{
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("folder"), elem.Text(" "+page.Title)),
	}
	if page.CopyURL != "" {
		children = append(children, elem.P(nil, swapLink(page.CopyURL, elem.Text("Copy this folder…"))))
	}
	if len(rows) == 0 {
		children = append(children, elem.P(nil, elem.Text("This directory is empty.")))
	} else {
		children = append(children, elem.Table(nil, elem.THead(nil, header), elem.TBody(nil, rows...)))
	}
	if page.Truncated {
		children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Only the first entries are shown.")))
	}
	children = append(children, ErrorSlot())
	if page.MkdirAction != "" {
		children = append(children, actionForm("post", page.MkdirAction,
			elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "path", attrs.Value: page.Path}),
			text("name", "new folder"),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create folder"))))
	}
	if page.UploadAction != "" {
		children = append(children, elem.Form(attrs.Props{
			attrs.Method: "post", attrs.Action: page.UploadAction, "enctype": "multipart/form-data",
			htmx.HXPost: page.UploadAction, htmx.HXEncoding: "multipart/form-data", htmx.HXTarget: "#manage-error",
		},
			elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "path", attrs.Value: page.Path}),
			elem.Label(attrs.Props{attrs.For: "filefield"}, elem.Text("Upload file ")),
			elem.Input(attrs.Props{attrs.Type: "file", attrs.Name: "filefield", attrs.ID: "filefield", attrs.Required: "true"}),
			replaceBox(),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Upload"))))
	}
	return elem.Div(nil, children...)
}

// StorageFilePage is the preview of one file.
type StorageFilePage struct {
	Crumbs elem.Node
	Name   string
	Size   string
	// Text is the beginning of a text file; ImageURL shows an image; both
	// empty means a binary file. Cut notes that Text is only the start.
	Text, ImageURL string
	Cut            bool
	DownloadURL    string
	DeleteAction   string
	CopyURL        string
}

// StorageFile renders the preview of a file.
func StorageFile(page StorageFilePage) elem.Node {
	children := []elem.Node{
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("text"), elem.Text(" "+page.Name)),
		elem.P(nil, elem.Text(page.Size+" "), elem.A(attrs.Props{attrs.Href: page.DownloadURL}, elem.Text("Download"))),
	}
	if page.CopyURL != "" {
		children = append(children, elem.P(nil, swapLink(page.CopyURL, elem.Text("Copy to…"))))
	}
	switch {
	case page.ImageURL != "":
		children = append(children, elem.Img(attrs.Props{attrs.Src: page.ImageURL, attrs.Alt: page.Name, attrs.Class: "preview-img"}))
	case page.Text != "":
		if page.Cut {
			children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("Only the beginning of the file is shown.")))
		}
		children = append(children, elem.Pre(attrs.Props{attrs.Class: "preview-text"}, elem.Text(page.Text)))
	default:
		children = append(children, elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("No preview for this kind of file.")))
	}
	children = append(children, ErrorSlot())
	if page.DeleteAction != "" {
		children = append(children, DropButton(page.DeleteAction, "Delete file", "Delete "+page.Name+"? This cannot be undone."))
	}
	return elem.Div(nil, children...)
}

// StorageTreeNode is one entry below a directory in the explorer.
type StorageTreeNode struct {
	Name    string
	Dir     bool
	OpenURL string
	// TreeURL returns the children of a directory.
	TreeURL string
}

// StorageTree is the explorer's content of a directory of a storage
// connection. The top level carries a link to the root listing.
func StorageTree(rootURL string, nodes []StorageTreeNode, truncated bool) elem.Node {
	items := make([]elem.Node, 0, len(nodes))
	for _, node := range nodes {
		if node.Dir {
			items = append(items, elem.Details(attrs.Props{attrs.Class: "tree-node"},
				elem.Summary(nil, swapLink(node.OpenURL, Labeled("folder", node.Name)...)),
				elem.Div(attrs.Props{htmx.HXGet: node.TreeURL, htmx.HXTrigger: "toggle from:closest details once", htmx.HXSwap: "innerHTML"}, elem.Text("loading…"))))
			continue
		}
		items = append(items, elem.Div(attrs.Props{attrs.Class: "tree-file"}, swapLink(node.OpenURL, Labeled("text", node.Name)...)))
	}
	if len(items) == 0 {
		items = append(items, elem.Em(nil, elem.Text("empty")))
	}
	if truncated {
		items = append(items, elem.Em(attrs.Props{attrs.Class: "hint"}, elem.Text("more in the listing")))
	}
	children := items
	if rootURL != "" {
		children = append([]elem.Node{elem.Div(attrs.Props{attrs.Class: "sql-nav"}, elem.Div(nil, swapLink(rootURL, Labeled("storage", "Files")...)))}, items...)
	}
	return elem.Div(nil, children...)
}

// Choice is one entry of a select.
type Choice struct{ Value, Label string }

// fileInput is the file field of an import form; it is only required when
// there is no storage to read from instead.
func fileInput(name, accept string, required bool) elem.Node {
	props := attrs.Props{attrs.Type: "file", attrs.Name: name, attrs.ID: name, attrs.Accept: accept}
	if required {
		props[attrs.Required] = "true"
	}
	return elem.Input(props)
}

// storageSource lets an import read its file from a storage connection
// instead of an upload. Nothing is rendered without a storage connection.
func storageSource(storages []Choice) elem.Node {
	if len(storages) == 0 {
		return elem.Span(nil)
	}
	options := []elem.Node{elem.Option(attrs.Props{attrs.Value: ""}, elem.Text("(upload a file)"))}
	for _, choice := range storages {
		options = append(options, elem.Option(attrs.Props{attrs.Value: choice.Value}, elem.Text(choice.Label)))
	}
	return elem.Span(attrs.Props{attrs.Class: "storage-source"},
		elem.Text(" or read from "),
		elem.Select(attrs.Props{attrs.Name: "storage_conn", "aria-label": "storage connection"}, options...),
		elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "storage_path", attrs.Placeholder: "path, e.g. exports/data.csv", "autocomplete": "off", attrs.Size: "28"}))
}

// SaveToStorage is the page that saves an export into a storage connection.
func SaveToStorage(action, source, defaultName string, targets []Choice) elem.Node {
	options := make([]elem.Node, 0, len(targets))
	for _, choice := range targets {
		options = append(options, elem.Option(attrs.Props{attrs.Value: choice.Value}, elem.Text(choice.Label)))
	}
	return elem.Div(nil,
		elem.H1(nil, Icon("storage"), elem.Text(" Save to storage")),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("The export is written straight into the storage, nothing is kept on this server. An existing file of that name is only replaced if you say so.")),
		ErrorSlot(),
		actionForm("post", action,
			elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: "source", attrs.Value: source}),
			elem.Select(attrs.Props{attrs.Name: "storage_conn", "aria-label": "storage connection"}, options...),
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "path", attrs.Placeholder: "folder (empty: top level)", "autocomplete": "off", attrs.Size: "30"}),
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "name", attrs.Placeholder: "file name (empty: " + defaultName + ")", "autocomplete": "off", attrs.Size: "40"}),
			replaceBox(),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Save"))))
}

// CopyFiles is the form that copies a file or folder to a storage connection;
// source names what is copied.
func CopyFiles(crumbs elem.Node, action, source string, targets []Choice) elem.Node {
	options := make([]elem.Node, 0, len(targets))
	for _, choice := range targets {
		options = append(options, elem.Option(attrs.Props{attrs.Value: choice.Value}, elem.Text(choice.Label)))
	}
	return elem.Div(nil,
		crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, Icon("storage"), elem.Text(" Copy "+source)),
		elem.P(attrs.Props{attrs.Class: "hint"}, elem.Text("A folder arrives as a folder of the same name inside the target. If a file exists there already, nothing is copied unless you allow replacing.")),
		ErrorSlot(),
		actionForm("post", action,
			elem.Select(attrs.Props{attrs.Name: "dest_conn", "aria-label": "target connection"}, options...),
			elem.Input(attrs.Props{attrs.Type: "text", attrs.Name: "dest_dir", attrs.Placeholder: "target folder (S3: bucket/folder)", "autocomplete": "off", attrs.Size: "40"}),
			replaceBox(),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Copy"))))
}

// replaceBox is the consent to overwrite an existing file.
func replaceBox() elem.Node {
	return elem.Label(nil,
		elem.Input(attrs.Props{attrs.Type: "checkbox", attrs.Name: "replace", attrs.Value: "on"}),
		elem.Text(" replace an existing file "))
}
