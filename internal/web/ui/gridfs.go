package ui

import (
	"strconv"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

// BucketList lists the GridFS buckets of a database.
func BucketList(buckets []Link, createAction string) elem.Node {
	children := []elem.Node{elem.H2(nil, elem.Text("GridFS buckets"))}
	if len(buckets) == 0 {
		children = append(children, elem.P(nil, elem.Text("No GridFS buckets.")))
	} else {
		items := make([]elem.Node, 0, len(buckets))
		for _, bucket := range buckets {
			items = append(items, elem.Li(nil, elem.A(attrs.Props{attrs.Href: bucket.URL}, elem.Text(bucket.Label))))
		}
		children = append(children, elem.Ul(attrs.Props{attrs.ID: "buckets"}, items...))
	}
	if createAction != "" {
		children = append(children, actionForm("post", createAction,
			text("bucket", "new bucket name"),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create bucket")),
		))
	}
	return elem.Div(nil, children...)
}

// FileRow is one stored file.
type FileRow struct {
	Name, ContentType, Size, Date, Metadata string
	// Download is the file's download URL; DeleteAction is empty when deleting
	// is not allowed.
	Download, DeleteAction string
}

// BucketPage is the bucket view.
type BucketPage struct {
	Crumbs                   elem.Node
	Name                     string
	Rows                     []FileRow
	Count, Skip              int64
	AvgChunk, TotalSize      string
	PrevURL, NextURL         string
	UploadAction, DropAction string
}

// Bucket renders the files of a bucket with upload and delete controls.
func Bucket(page BucketPage) elem.Node {
	header := elem.Tr(nil,
		elem.Th(nil, elem.Text("filename")), elem.Th(nil, elem.Text("contentType")),
		elem.Th(nil, elem.Text("length")), elem.Th(nil, elem.Text("uploadDate")),
		elem.Th(nil, elem.Text("metadata")), elem.Th(nil), elem.Th(nil))
	rows := make([]elem.Node, 0, len(page.Rows))
	for _, row := range page.Rows {
		cells := []elem.Node{
			elem.Td(nil, elem.Text(row.Name)), elem.Td(nil, elem.Text(row.ContentType)),
			elem.Td(nil, elem.Text(row.Size)), elem.Td(nil, elem.Text(row.Date)),
			elem.Td(attrs.Props{attrs.Class: "tableContent"}, elem.Text(row.Metadata)),
			elem.Td(nil, elem.A(attrs.Props{attrs.Href: row.Download}, elem.Text("Download"))),
		}
		if row.DeleteAction != "" {
			cells = append(cells, elem.Td(nil, DropButton(row.DeleteAction, "Delete", "Delete file "+row.Name+"?")))
		} else {
			cells = append(cells, elem.Td(nil))
		}
		rows = append(rows, elem.Tr(nil, cells...))
	}
	children := []elem.Node{
		page.Crumbs,
		elem.H1(attrs.Props{attrs.ID: "pageTitle"}, elem.Text("Viewing Bucket: "+page.Name)),
		elem.P(nil, elem.Text(strconv.FormatInt(page.Count, 10)+" files, "+page.TotalSize+" in total, average chunk size "+page.AvgChunk)),
		elem.Table(nil, elem.THead(nil, header), elem.TBody(nil, rows...)),
	}
	if page.PrevURL != "" {
		children = append(children, elem.A(attrs.Props{attrs.Href: page.PrevURL}, elem.Text("« Previous")), elem.Text(" "))
	}
	if page.NextURL != "" {
		children = append(children, elem.A(attrs.Props{attrs.Href: page.NextURL}, elem.Text("Next »")))
	}
	if page.UploadAction != "" {
		children = append(children, ErrorSlot(), elem.Form(attrs.Props{
			attrs.Method: "post", attrs.Action: page.UploadAction, "enctype": "multipart/form-data",
			htmx.HXPost: page.UploadAction, htmx.HXEncoding: "multipart/form-data", htmx.HXTarget: "#manage-error",
		},
			elem.Label(attrs.Props{attrs.For: "filefield"}, elem.Text("Upload file ")),
			elem.Input(attrs.Props{attrs.Type: "file", attrs.Name: "filefield", attrs.ID: "filefield", attrs.Required: "true"}),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Upload")),
		))
	}
	if page.DropAction != "" {
		children = append(children, DropButton(page.DropAction, "Delete bucket", "Delete bucket "+page.Name+" with all its files?"))
	}
	return elem.Div(nil, children...)
}
