// Package notification composes AVENZA's emails (one-time codes, account
// notices, invitations) and hands them to a mailer.Sender. Templates are
// plain and readable in any client; every email has a text and an HTML part.
//
// Email bodies contain codes and links: never log them.
package notification

import (
	"bytes"
	"context"
	"fmt"
	htmltemplate "html/template"
	"net/url"
	texttemplate "text/template"
	"time"

	"github.com/mr-keshavraj/avenza-backend/internal/platform/mailer"
)

// Emailer renders and sends emails.
type Emailer struct {
	sender    mailer.Sender
	webOrigin string
}

// NewEmailer creates an emailer. webOrigin is the web app's origin, used
// for links (no trailing slash).
func NewEmailer(sender mailer.Sender, webOrigin string) *Emailer {
	return &Emailer{sender: sender, webOrigin: webOrigin}
}

// InvitationEmail is the data for an invitation.
type InvitationEmail struct {
	To        string
	Name      string // invitee's name, if known
	ShopName  string
	Role      string // "owner" or "employee"
	Token     string // plain token: only ever placed in the link
	ExpiresAt time.Time
}

// InvitationPath is the web route that opens an invitation; the token is the last segment.
const InvitationPath = "/invite/"

type data struct {
	Name      string
	Code      string
	Minutes   int
	ShopName  string
	RoleLabel string
	Link      string
	LoginURL  string
	ForgotURL string
	Expires   string
}

// SendVerifyOTP emails the registration verification code.
func (e *Emailer) SendVerifyOTP(ctx context.Context, to, name, code string, validFor time.Duration) error {
	return e.send(ctx, to, "Your AVENZA verification code: "+code, "verify",
		data{Name: name, Code: code, Minutes: int(validFor.Minutes())})
}

// SendResetOTP emails the password reset code.
func (e *Emailer) SendResetOTP(ctx context.Context, to, name, code string, validFor time.Duration) error {
	return e.send(ctx, to, "Your AVENZA password reset code: "+code, "reset",
		data{Name: name, Code: code, Minutes: int(validFor.Minutes())})
}

// SendAlreadyRegistered tells an existing user that someone tried to
// register with their email (the API responds identically either way).
func (e *Emailer) SendAlreadyRegistered(ctx context.Context, to, name string) error {
	return e.send(ctx, to, "You already have an AVENZA account", "exists",
		data{Name: name, LoginURL: e.webOrigin + "/login", ForgotURL: e.webOrigin + "/forgot-password"})
}

// SendInvitation emails an invitation link.
func (e *Emailer) SendInvitation(ctx context.Context, inv InvitationEmail) error {
	role := "an employee"
	if inv.Role == "owner" {
		role = "the owner"
	}
	return e.send(ctx, inv.To, "You're invited to "+inv.ShopName+" on AVENZA", "invite", data{
		Name:      inv.Name,
		ShopName:  inv.ShopName,
		RoleLabel: role,
		Link:      e.webOrigin + InvitationPath + url.PathEscape(inv.Token),
		Expires:   inv.ExpiresAt.In(ist).Format("2 Jan 2006, 3:04 PM") + " IST",
	})
}

var ist = time.FixedZone("IST", 5*60*60+30*60)

func (e *Emailer) send(ctx context.Context, to, subject, name string, d data) error {
	var text, html bytes.Buffer
	if err := textTemplates.ExecuteTemplate(&text, name, d); err != nil {
		return fmt.Errorf("notification: render %s text: %w", name, err)
	}
	if err := htmlTemplates.ExecuteTemplate(&html, name, d); err != nil {
		return fmt.Errorf("notification: render %s html: %w", name, err)
	}
	if err := e.sender.Send(ctx, mailer.Message{To: to, Subject: subject, Text: text.String(), HTML: html.String()}); err != nil {
		return fmt.Errorf("notification: send %s: %w", name, err)
	}
	return nil
}

var textTemplates = texttemplate.Must(texttemplate.New("").Parse(`
{{define "greeting"}}Hello{{if .Name}} {{.Name}}{{end}},{{end}}
{{define "footer"}}
--
AVENZA · Shop smarter, locally.
This is an automated message; please don't reply.{{end}}

{{define "verify"}}{{template "greeting" .}}

Your AVENZA verification code is:

    {{.Code}}

It expires in {{.Minutes}} minutes. Enter it on the sign-up page to finish creating your account.

If you didn't sign up for AVENZA, you can ignore this email. Never share this code with anyone.
{{template "footer"}}{{end}}

{{define "reset"}}{{template "greeting" .}}

Use this code to reset your AVENZA password:

    {{.Code}}

It expires in {{.Minutes}} minutes.

If you didn't ask to reset your password, you can ignore this email; your password stays the same. Never share this code with anyone.
{{template "footer"}}{{end}}

{{define "exists"}}{{template "greeting" .}}

Someone tried to create an AVENZA account with this email address, but you already have one.

Sign in: {{.LoginURL}}
Forgot your password? {{.ForgotURL}}

If this wasn't you, you can ignore this email. Nothing has changed on your account.
{{template "footer"}}{{end}}

{{define "invite"}}{{template "greeting" .}}

You've been invited to join {{.ShopName}} on AVENZA as {{.RoleLabel}}.

Open this link to accept the invitation and set up your sign-in:
{{.Link}}

The link works once and expires on {{.Expires}}.

If you weren't expecting this invitation, you can ignore this email.
{{template "footer"}}{{end}}
`))

var htmlTemplates = htmltemplate.Must(htmltemplate.New("").Parse(`
{{define "open"}}<!DOCTYPE html>
<html lang="en"><head><meta charset="utf-8"><meta name="viewport" content="width=device-width, initial-scale=1"></head>
<body style="margin:0;padding:0;background:#F8FAFC;font-family:Arial,Helvetica,sans-serif;color:#1E293B;">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="background:#F8FAFC;padding:24px 12px;">
<tr><td align="center">
<table role="presentation" width="100%" cellpadding="0" cellspacing="0" style="max-width:520px;background:#FFFFFF;border:1px solid #E2E8F0;border-radius:16px;">
<tr><td style="background:#0A7BBF;border-radius:16px 16px 0 0;padding:20px 28px;color:#FFFFFF;font-size:20px;font-weight:bold;letter-spacing:1px;">AVENZA</td></tr>
<tr><td style="padding:28px;font-size:15px;line-height:1.6;">
<p style="margin:0 0 16px;">Hello{{if .Name}} {{.Name}}{{end}},</p>{{end}}

{{define "close"}}</td></tr>
<tr><td style="padding:16px 28px;border-top:1px solid #E2E8F0;color:#475569;font-size:12px;">AVENZA · Shop smarter, locally.<br>This is an automated message; please don't reply.</td></tr>
</table></td></tr></table></body></html>{{end}}

{{define "code"}}<p style="margin:24px 0;text-align:center;"><span style="display:inline-block;padding:12px 24px;background:#F8FAFC;border:1px solid #E2E8F0;border-radius:12px;font-size:28px;font-weight:bold;letter-spacing:8px;color:#0868A3;">{{.Code}}</span></p>{{end}}

{{define "button"}}<p style="margin:24px 0;text-align:center;"><a href="{{.}}" style="display:inline-block;padding:12px 24px;background:#0A7BBF;color:#FFFFFF;text-decoration:none;border-radius:12px;font-weight:bold;">{{end}}

{{define "verify"}}{{template "open" .}}
<p style="margin:0 0 8px;">Your AVENZA verification code is:</p>
{{template "code" .}}
<p style="margin:0 0 16px;">It expires in {{.Minutes}} minutes. Enter it on the sign-up page to finish creating your account.</p>
<p style="margin:0;color:#475569;">If you didn't sign up for AVENZA, you can ignore this email. Never share this code with anyone.</p>
{{template "close" .}}{{end}}

{{define "reset"}}{{template "open" .}}
<p style="margin:0 0 8px;">Use this code to reset your AVENZA password:</p>
{{template "code" .}}
<p style="margin:0 0 16px;">It expires in {{.Minutes}} minutes.</p>
<p style="margin:0;color:#475569;">If you didn't ask to reset your password, you can ignore this email; your password stays the same. Never share this code with anyone.</p>
{{template "close" .}}{{end}}

{{define "exists"}}{{template "open" .}}
<p style="margin:0 0 16px;">Someone tried to create an AVENZA account with this email address, but you already have one.</p>
{{template "button" .LoginURL}}Sign in</a></p>
<p style="margin:0 0 16px;">Forgot your password? <a href="{{.ForgotURL}}" style="color:#0A7BBF;">Reset it here</a>.</p>
<p style="margin:0;color:#475569;">If this wasn't you, you can ignore this email. Nothing has changed on your account.</p>
{{template "close" .}}{{end}}

{{define "invite"}}{{template "open" .}}
<p style="margin:0 0 16px;">You've been invited to join <strong>{{.ShopName}}</strong> on AVENZA as {{.RoleLabel}}.</p>
{{template "button" .Link}}Accept invitation</a></p>
<p style="margin:0 0 16px;font-size:13px;color:#475569;">Or paste this link into your browser:<br><a href="{{.Link}}" style="color:#0A7BBF;word-break:break-all;">{{.Link}}</a></p>
<p style="margin:0 0 16px;">The link works once and expires on {{.Expires}}.</p>
<p style="margin:0;color:#475569;">If you weren't expecting this invitation, you can ignore this email.</p>
{{template "close" .}}{{end}}
`))
