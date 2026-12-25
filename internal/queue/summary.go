package queue

import (
	"fmt"
	"strings"
	"time"
)

func (q *Queue) itemSummary(it Item) ItemSummary {
	auth := (it.Status == StatusPending || it.Status == StatusPaused) &&
		q.authorized(it.ID) && q.Authorization.ItemHashes[it.ID] == it.RequestHash
	return ItemSummary{
		ID:           it.ID,
		Request:      it.Request,
		Status:       it.Status,
		Attempts:     it.Attempts,
		MaxAttempts:  effectiveMaxAttempts(&it),
		RunID:        it.RunID,
		Outcome:      it.Outcome,
		Summary:      it.Summary,
		Error:        it.Error,
		NeedsReview:  it.NeedsReview,
		ReviewReason: it.NeedsReviewReason,
		TestsSummary: it.TestsSummary,
		GitSummary:   it.GitSummary,
		TokenSummary: it.TokenSummary,
		Authorized:   auth,
		CreatedAt:    it.CreatedAt,
		UpdatedAt:    it.UpdatedAt,
		EndedAt:      it.EndedAt,
	}
}

func joinUnique(parts []string) string {
	seen := map[string]bool{}
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return strings.Join(out, " · ")
}

// Summary builds the batch summary: status counts, ordered item outcomes,
// aggregated test/Git/token text, live and history projections, and concrete
// next actions. It never invents outcomes for items that have not finished.
func (q *Queue) Summary() Summary {
	s := Summary{
		Workspace:        q.Workspace,
		GeneratedAt:      time.Now().UTC(),
		Armed:            q.Armed,
		Paused:           q.Paused,
		StopAfterCurrent: q.StopAfterCurrent,
		ActiveItemID:     q.ActiveItemID,
		ActiveRunID:      q.ActiveRunID,
		Items:            make([]ItemSummary, 0, len(q.Items)),
		Live:             []ItemSummary{},
		History:          []ItemSummary{},
	}
	var tests, git, tokens []string
	for _, it := range q.Items {
		is := q.itemSummary(it)
		s.Items = append(s.Items, is)
		s.Counts.Total++
		switch it.Status {
		case StatusPending:
			s.Counts.Pending++
		case StatusRunning:
			s.Counts.Running++
		case StatusSucceeded:
			s.Counts.Succeeded++
		case StatusFailed:
			s.Counts.Failed++
		case StatusSkipped:
			s.Counts.Skipped++
		case StatusPaused:
			s.Counts.Paused++
		case StatusCancelled:
			s.Counts.Cancelled++
		}
		if is.Authorized {
			s.Counts.Authorized++
		}
		if it.Status.Terminal() {
			s.History = append(s.History, is)
		} else {
			s.Live = append(s.Live, is)
		}
		if it.Status == StatusSucceeded || it.Status == StatusFailed || it.Status == StatusPaused {
			tests = append(tests, it.TestsSummary)
			git = append(git, it.GitSummary)
			tokens = append(tokens, it.TokenSummary)
		}
	}
	s.TestsSummary = joinUnique(tests)
	s.GitSummary = joinUnique(git)
	s.TokenSummary = joinUnique(tokens)
	s.NextActions = q.nextActions(s)
	return s
}

// nextActions derives honest, status-aware operator next steps.
func (q *Queue) nextActions(s Summary) []string {
	var out []string
	add := func(msg string) {
		for _, existing := range out {
			if existing == msg {
				return
			}
		}
		out = append(out, msg)
	}
	if s.Counts.Total == 0 {
		add("add a follow-up request to the queue")
	}
	if s.Counts.Running > 0 && s.StopAfterCurrent {
		add("wait for the active item to finish, then review the queue")
	}
	if s.Counts.Running > 0 && !s.StopAfterCurrent {
		add("wait for the active item to finish")
	}
	if s.Paused {
		add("resume the queue to dispatch the next authorized item")
	}
	if !s.Armed {
		add("arm the queue to allow dispatch")
	}
	if s.Counts.Paused > 0 {
		for _, is := range s.Live {
			if is.Status == StatusPaused {
				add(fmt.Sprintf("review paused item %s before resuming", is.ID))
				break
			}
		}
	}
	if s.Counts.Failed > 0 {
		add("retry failed items explicitly within their attempt limit, or skip them")
	}
	if s.Counts.Pending > 0 && s.Counts.Running == 0 {
		needsAuth := 0
		for _, is := range s.Items {
			if is.Status == StatusPending && !is.Authorized {
				needsAuth++
			}
		}
		if needsAuth == s.Counts.Pending {
			add("authorize the pending batch to bind consent for its requests")
		} else if needsAuth > 0 {
			add("re-authorize or skip pending items added or edited since authorization")
		}
	}
	if len(out) == 0 {
		add("review the batch summary and add another follow-up")
	}
	return out
}

// Live returns display projections of non-terminal items in FIFO order.
func (q *Queue) Live() []ItemSummary {
	var out []ItemSummary
	for _, it := range q.Items {
		if !it.Status.Terminal() {
			out = append(out, q.itemSummary(it))
		}
	}
	return out
}

// History returns display projections of terminal items in FIFO order.
func (q *Queue) History() []ItemSummary {
	var out []ItemSummary
	for _, it := range q.Items {
		if it.Status.Terminal() {
			out = append(out, q.itemSummary(it))
		}
	}
	return out
}
