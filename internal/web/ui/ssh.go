package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
)

// SSHForm holds the non-secret SSH tunnel settings shown in the connection
// form. Passwords and keys are never prefilled: leaving them empty while
// editing keeps the stored ones.
type SSHForm struct {
	Enabled          bool
	Host, Port, User string
	Auth             string // "password" or "key"
	HostKey          string
}

// sshSection renders the collapsible "SSH tunnel" part of the connection
// form. A <details> element keeps it free of scripts.
func sshSection(form SSHForm, editing bool) elem.Node {
	field := func(name, placeholder, value string, extra attrs.Props) elem.Node {
		props := attrs.Props{attrs.Type: "text", attrs.Name: name, attrs.Placeholder: placeholder, "autocomplete": "off"}
		if value != "" {
			props[attrs.Value] = value
		}
		for key, val := range extra {
			props[key] = val
		}
		return elem.Input(props)
	}
	secret := func(name, placeholder string) elem.Node {
		if editing && form.Enabled {
			placeholder += " (leave empty to keep)"
		}
		return field(name, placeholder, "", attrs.Props{attrs.Type: "password", "autocomplete": "new-password"})
	}
	auth := form.Auth
	if auth == "" {
		auth = "password"
	}
	authOption := func(value, label string) elem.Node {
		props := attrs.Props{attrs.Value: value}
		if auth == value {
			props[attrs.Selected] = "true"
		}
		return elem.Option(props, elem.Text(label))
	}
	enable := attrs.Props{attrs.Type: "checkbox", attrs.Name: "ssh", attrs.Value: "on", attrs.ID: "ssh"}
	if form.Enabled {
		enable[attrs.Checked] = "true"
	}
	body := []elem.Node{
		elem.Div(nil,
			elem.Input(enable),
			elem.Label(attrs.Props{attrs.For: "ssh"}, elem.Text("Connect through an SSH tunnel")),
		),
		field("ssh_host", "SSH host", form.Host, nil),
		field("ssh_port", "port (22)", form.Port, attrs.Props{attrs.Size: "6"}),
		field("ssh_user", "SSH user", form.User, nil),
		elem.Select(attrs.Props{attrs.Name: "ssh_auth"}, authOption("password", "Password"), authOption("key", "Private key")),
		secret("ssh_password", "SSH password"),
		elem.Textarea(attrs.Props{attrs.Name: "ssh_key", attrs.Placeholder: "private key (PEM)", attrs.Rows: "4", attrs.Cols: "60", "spellcheck": "false", "autocomplete": "off"}, elem.Text("")),
		secret("ssh_passphrase", "key passphrase (optional)"),
		field("ssh_hostkey", "host key fingerprint SHA256:... (empty: looked up and pinned on save)", form.HostKey, attrs.Props{attrs.Size: "60"}),
	}
	props := attrs.Props{attrs.Class: "ssh-section"}
	if form.Enabled {
		props["open"] = "true"
	}
	return elem.Details(props, append([]elem.Node{elem.Summary(nil, elem.Text("SSH tunnel"))}, body...)...)
}
