package ui

import (
	"fmt"
	"strconv"
	"strings"

	"rsc.io/qr"

	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
	"github.com/chasefleming/elem-go/htmx"
)

func field(label, id, name, kind, autocomplete string) []elem.Node {
	return []elem.Node{
		elem.Label(attrs.Props{attrs.For: id}, elem.Text(label)),
		elem.Input(attrs.Props{attrs.Type: kind, attrs.ID: id, attrs.Name: name, attrs.Autocomplete: autocomplete, attrs.Required: "true"}),
	}
}

func authPage(title, message string, form elem.Node, links ...elem.Node) elem.Node {
	children := []elem.Node{elem.H1(nil, elem.Text(title))}
	if message != "" {
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text(message)))
	}
	children = append(children, form)
	return elem.Div(attrs.Props{attrs.Class: "narrow"}, append(children, links...)...)
}

func hidden(name, value string) elem.Node {
	return elem.Input(attrs.Props{attrs.Type: "hidden", attrs.Name: name, attrs.Value: value})
}

// PasskeyLogin carries the URLs of the passkey sign-in ceremony.
type PasskeyLogin struct{ BeginURL, FinishURL, Origin string }

// SignIn renders the sign-in form with the hints password managers look for.
func SignIn(action, registerURL, csrfToken, message string, canRegister bool, passkey *PasskeyLogin) elem.Node {
	children := []elem.Node{hidden("_csrf", csrfToken)}
	children = append(children, field("Email", "email", "email", "email", "username")...)
	children = append(children, field("Password", "password", "password", "password", "current-password")...)
	children = append(children, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Sign in")))
	var links []elem.Node
	if passkey != nil {
		links = append(links,
			elem.Div(attrs.Props{attrs.ID: "passkey-error", attrs.Role: "alert", "hidden": "true"}),
			elem.Button(attrs.Props{attrs.Type: "button", "data-passkey": "login", "data-begin": passkey.BeginURL, "data-finish": passkey.FinishURL, "data-origin": passkey.Origin}, elem.Text("Sign in with a passkey")))
	}
	if canRegister {
		links = append(links, elem.P(nil, elem.A(attrs.Props{attrs.Href: registerURL}, elem.Text("Create an account"))))
	}
	return authPage("Sign in", message, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action}, children...), links...)
}

// Register renders the account creation form.
func Register(action, signInURL, csrfToken, message string) elem.Node {
	children := []elem.Node{hidden("_csrf", csrfToken)}
	children = append(children, field("Email", "email", "email", "email", "username")...)
	children = append(children, field("Password (10 or more characters)", "password", "password", "password", "new-password")...)
	children = append(children, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create account")))
	return authPage("Create an account", message,
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action}, children...),
		elem.P(nil, elem.Text("An admin has to approve new accounts before they can sign in. "), elem.A(attrs.Props{attrs.Href: signInURL}, elem.Text("Back to sign in"))))
}

// TwoFactor is the state the account page needs for its two-factor section.
type TwoFactor struct {
	// Available is false when the server has no encryption box.
	Available bool
	Enabled   bool
	CodesLeft int
	// SetupAction, DisableAction and RecoveryAction are POST URLs.
	SetupAction, DisableAction, RecoveryAction string
}

func twoFactorSection(t TwoFactor) []elem.Node {
	if !t.Available {
		return nil
	}
	nodes := []elem.Node{elem.H2(nil, elem.Text("Two-factor authentication"))}
	if !t.Enabled {
		return append(nodes,
			elem.P(nil, elem.Text("Protect your account with a code from an authenticator app.")),
			elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: t.SetupAction},
				elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Set up two-factor authentication"))))
	}
	nodes = append(nodes, elem.P(nil, elem.Text("Two-factor authentication is on. Unused recovery codes: "+strconv.Itoa(t.CodesLeft)+".")))
	for _, form := range []struct{ action, button string }{{t.RecoveryAction, "Create new recovery codes"}, {t.DisableAction, "Turn off"}} {
		children := append(field("Your password", "pw-"+form.button, "password", "password", "current-password"),
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text(form.button)))
		nodes = append(nodes, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: form.action}, children...))
	}
	return nodes
}

// qrSVG draws text as a QR code without any image dependency.
func qrSVG(text string) elem.Node {
	code, err := qr.Encode(text, qr.M)
	if err != nil {
		return elem.Text("")
	}
	const quiet = 4
	size := code.Size + 2*quiet
	var b strings.Builder
	fmt.Fprintf(&b, `<svg xmlns="http://www.w3.org/2000/svg" viewBox="0 0 %d %d" width="220" height="220" role="img" aria-label="QR code" shape-rendering="crispEdges"><rect width="100%%" height="100%%" fill="#fff"/>`, size, size)
	for y := range code.Size {
		for x := range code.Size {
			if code.Black(x, y) {
				fmt.Fprintf(&b, `<rect x="%d" y="%d" width="1" height="1"/>`, x+quiet, y+quiet)
			}
		}
	}
	b.WriteString("</svg>")
	return elem.Raw(b.String())
}

// TOTPSetup shows the secret and QR code and asks for a first code.
func TOTPSetup(secret, uri, action string) elem.Node {
	form := append(field("Code from the app", "code", "code", "text", "one-time-code"),
		elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Turn on")))
	return elem.Div(attrs.Props{attrs.Class: "narrow"},
		elem.H1(nil, elem.Text("Set up two-factor authentication")),
		elem.P(nil, elem.Text("Scan this code with an authenticator app, or type the key in by hand, then enter the code the app shows.")),
		qrSVG(uri),
		elem.P(nil, elem.Code(nil, elem.Text(secret))),
		elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action}, form...),
	)
}

// RecoveryCodes shows fresh recovery codes, once.
func RecoveryCodes(codes []string, doneURL string) elem.Node {
	items := make([]elem.Node, 0, len(codes))
	for _, code := range codes {
		items = append(items, elem.Li(nil, elem.Code(nil, elem.Text(code))))
	}
	return elem.Div(attrs.Props{attrs.Class: "narrow"},
		elem.H1(nil, elem.Text("Recovery codes")),
		elem.P(attrs.Props{attrs.Role: "status"}, elem.Text("Save these codes now; they are not shown again. Each works once if you lose your authenticator.")),
		elem.Ul(nil, items...),
		elem.A(attrs.Props{attrs.Href: doneURL}, elem.Text("Done")),
	)
}

// SecondFactor asks for the code after the password was accepted.
func SecondFactor(action, csrfToken, message string) elem.Node {
	children := []elem.Node{hidden("_csrf", csrfToken)}
	children = append(children, field("Code from your authenticator app, or a recovery code", "code", "code", "text", "one-time-code")...)
	children = append(children, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Continue")))
	return authPage("Two-factor authentication", message, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: action}, children...))
}

// PasskeyRow is one registered passkey.
type PasskeyRow struct {
	Name, Created, LastUsed, DeleteAction string
}

// Passkeys is the passkey section of the account page.
type Passkeys struct {
	Available           bool
	Rows                []PasskeyRow
	BeginURL, FinishURL string
	Origin              string
}

func passkeySection(p Passkeys) []elem.Node {
	if !p.Available {
		return nil
	}
	nodes := []elem.Node{elem.H2(nil, elem.Text("Passkeys")),
		elem.P(nil, elem.Text("Sign in without a password using your device, a security key or a password manager."))}
	if len(p.Rows) > 0 {
		items := make([]elem.Node, 0, len(p.Rows))
		for _, row := range p.Rows {
			used := "never used"
			if row.LastUsed != "" {
				used = "last used " + row.LastUsed
			}
			items = append(items, elem.Li(nil, elem.Strong(nil, elem.Text(row.Name)), elem.Text(" – added "+row.Created+", "+used+" "),
				DropButton(row.DeleteAction, "Remove", "Remove passkey "+row.Name+"?")))
		}
		nodes = append(nodes, elem.Ul(nil, items...))
	}
	return append(nodes, ErrorSlot(),
		elem.Div(attrs.Props{attrs.ID: "passkey-error", attrs.Role: "alert", "hidden": "true"}),
		elem.Div(attrs.Props{attrs.Class: "inline"},
			elem.Input(attrs.Props{attrs.Type: "text", attrs.ID: "passkey-name", attrs.Placeholder: "name, for example Laptop", attrs.Value: "", "maxlength": "60"}),
			elem.Button(attrs.Props{attrs.Type: "button", "data-passkey": "register", "data-begin": p.BeginURL, "data-finish": p.FinishURL, "data-origin": p.Origin}, elem.Text("Add a passkey"))),
	)
}

// Account renders the signed-in user's own settings.
func Account(email, passwordAction string, forced bool, factor TwoFactor, passkeys Passkeys, agents AgentToken) elem.Node {
	children := []elem.Node{elem.H1(nil, elem.Text("Account")), elem.P(nil, elem.Text("Signed in as "+email))}
	if forced {
		children = append(children, elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text("An admin set a temporary password. Choose your own before you continue.")))
	}
	form := []elem.Node{elem.H2(nil, elem.Text("Change password"))}
	form = append(form, field("Current password", "current", "current", "password", "current-password")...)
	form = append(form, field("New password (10 or more characters)", "next", "next", "password", "new-password")...)
	form = append(form, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Change password")))
	children = append(children, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: passwordAction}, form...))
	children = append(children, passkeySection(passkeys)...)
	children = append(children, twoFactorSection(factor)...)
	return elem.Div(attrs.Props{attrs.Class: "narrow"}, append(children, agentTokenSection(agents)...)...)
}

// UserRow is one account in the admin list.
type UserRow struct {
	ID, Email, Role, Status string
	Self                    bool
	// Actions maps a button label to its POST URL; DeleteAction is the DELETE URL.
	Actions      []Link
	DeleteAction string
}

// Users renders the admin's user list.
func Users(rows []UserRow) elem.Node {
	body := make([]elem.Node, 0, len(rows))
	for _, row := range rows {
		actions := []elem.Node{}
		for _, action := range row.Actions {
			actions = append(actions, elem.Button(attrs.Props{
				attrs.Type: "button", htmx.HXPost: action.URL, htmx.HXTarget: "#manage-error",
			}, elem.Text(action.Label)))
		}
		if row.DeleteAction != "" {
			actions = append(actions, DropButton(row.DeleteAction, "Delete", "Delete account "+row.Email+"?"))
		}
		email := row.Email
		if row.Self {
			email += " (you)"
		}
		body = append(body, elem.Tr(attrs.Props{attrs.ID: "user-" + row.ID},
			elem.Td(nil, elem.Text(email)), elem.Td(nil, elem.Text(row.Role)), elem.Td(nil, elem.Text(row.Status)),
			elem.Td(attrs.Props{attrs.Class: "actions"}, actions...)))
	}
	return elem.Div(nil,
		elem.H1(nil, elem.Text("Users")),
		ErrorSlot(),
		elem.Table(nil,
			elem.THead(nil, elem.Tr(nil, elem.Th(nil, elem.Text("Email")), elem.Th(nil, elem.Text("Role")), elem.Th(nil, elem.Text("Status")), elem.Th(nil))),
			elem.TBody(nil, body...)),
	)
}
