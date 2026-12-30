package provider

import (
	"slices"
	"strings"

	"github.com/yetone/magpie/internal/catalog"
	"github.com/yetone/magpie/internal/codexcat"
)

// CodexAutoReview is the reviewer model of OpenAI's that Codex asks its
// auto-review of an approval (the guardian) on.
const CodexAutoReview = codexcat.Reviewer

// CodexReviewAvailable reports whether an active ChatGPT sign-in can
// review for free. The backend keeps hidden jobs apart from picker models.
func CodexReviewAvailable() bool {
	p, ok := find(sharedAll(), "codex")
	if !ok || !p.On() || p.Account == nil || p.Account.Agent != "codex" || !p.ServesAgent("codex") {
		return false
	}
	for _, a := range p.AccountsOn() {
		if !ChatGPTReviewFree(CodexAutoReview, a.Account.Plan) {
			continue
		}
		if a.Account.Lists(CodexAutoReview) || slices.Contains(catalog.LiveHidden(accountModels("codex", a.Account.User)), CodexAutoReview) {
			return true
		}
	}
	return false
}

// ChatGPTReviewFree says whether a call on model by a ChatGPT account on
// plan is free, counted in none of its usage windows and charged nothing:
// Codex's reviewer model, codex-auto-review, since OpenAI made Auto-review
// free for every user signed in through a ChatGPT account (2026-10-06,
// #1593, hywang1230; thsottiaux's "Day 2.1"), but not on a Free plan,
// where cybercaius on Discord measured it spending the allowance. A
// review run on another model (one that follows the session, or a stand-in
// magpie routes it to), or through an API key, is a call like any other.
func ChatGPTReviewFree(model, plan string) bool {
	return strings.EqualFold(strings.TrimSpace(model), CodexAutoReview) && !chatGPTFree(plan)
}

// chatGPTFree is whether plan, as a ChatGPT sign-in names it, is the Free
// one: "" is a plan magpie doesn't know, not Free.
func chatGPTFree(plan string) bool { return strings.EqualFold(strings.TrimSpace(plan), "free") }

// codexReviewFree says whether a call on model through p costs nothing:
// p is the Codex subscription, which only ever holds ChatGPT sign-ins (an
// API key's auth.json is no account of it, codexAccount), and the call is
// one ChatGPTReviewFree. The plan is the one Codex is signed in to now; a
// Codex magpie can't read the plan of, or one signed out since the call,
// is taken as a paid plan, as the gateway's caps take it (capHeld). The
// ChatGPT API subscription (chatgpt-api) is not covered: OpenAI said it of
// Codex's own sign-in, not of its API.
func (p *Provider) codexReviewFree(model string) bool {
	if p.ID != "codex" || p.Account != nil && p.Account.Agent != "codex" {
		return false
	}
	plan := ""
	if p.Account != nil {
		plan = p.Account.Plan
	}
	return ChatGPTReviewFree(model, plan)
}
