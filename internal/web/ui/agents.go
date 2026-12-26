package ui

import (
	"github.com/chasefleming/elem-go"
	"github.com/chasefleming/elem-go/attrs"
)

// AgentToken is the account page's part for agents; Available is false where
// they cannot connect over HTTP.
type AgentToken struct {
	Available bool
	// Created is the date of the current token, empty without one.
	Created                    string
	CreateAction, RevokeAction string
}

func agentTokenSection(token AgentToken) []elem.Node {
	if !token.Available {
		return nil
	}
	state := "You have no token."
	if token.Created != "" {
		state = "Your token was created on " + token.Created + ". A new one replaces it."
	}
	form := []elem.Node{elem.H2(nil, elem.Text("Agents (MCP)")),
		elem.P(nil, elem.Text("A token lets an agent use the connections you opened to agents. "+state))}
	form = append(form, field("Current password", "token-password", "current", "password", "current-password")...)
	form = append(form, elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Create token")))
	nodes := []elem.Node{elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: token.CreateAction}, form...)}
	if token.Created != "" {
		nodes = append(nodes, elem.Form(attrs.Props{attrs.Method: "post", attrs.Action: token.RevokeAction},
			elem.Button(attrs.Props{attrs.Type: "submit"}, elem.Text("Revoke token"))))
	}
	return nodes
}

// NewAgentToken shows a fresh token, the only time it can be seen.
func NewAgentToken(token, endpoint, back string) elem.Node {
	return elem.Div(attrs.Props{attrs.Class: "narrow"},
		elem.H1(nil, elem.Text("Agent token")),
		elem.P(attrs.Props{attrs.Role: "alert"}, elem.Text("Copy it now. It is not shown again.")),
		elem.Pre(nil, elem.Code(nil, elem.Text(token))),
		elem.P(nil, elem.Text("Give your agent the MCP address of this server, "+endpoint+" below the server's host name, with the header:")),
		elem.Pre(nil, elem.Code(nil, elem.Text("Authorization: Bearer "+token))),
		elem.P(nil, elem.A(attrs.Props{attrs.Href: back}, elem.Text("Back to the account"))),
	)
}
