// Copyright 2026 Obmondo
// SPDX-License-Identifier: Apache-2.0

package forge

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strconv"
	"time"
)

// PR is an open pull request (merge request on GitLab).
type PR struct {
	// Number is the PR's number on GitHub and Gitea, and the iid on GitLab.
	Number int
	URL    string
}

// PRState is where a pull request stands.
type PRState int

const (
	PROpen PRState = iota
	PRMerged
	PRClosed
)

// pullRequest holds the fields kubeaid-cli reads from all three forges.
type pullRequest struct {
	Number  int    `json:"number"`   // GitHub, Gitea
	IID     int    `json:"iid"`      // GitLab
	HTMLURL string `json:"html_url"` // GitHub, Gitea
	WebURL  string `json:"web_url"`  // GitLab
	State   string `json:"state"`
	Merged  bool   `json:"merged"` // GitHub, Gitea
	Head    struct {
		Ref string `json:"ref"`
	} `json:"head"`
	Base struct {
		Ref string `json:"ref"`
	} `json:"base"`
}

func (p pullRequest) pr() *PR {
	if p.IID != 0 {
		return &PR{Number: p.IID, URL: p.WebURL}
	}
	return &PR{Number: p.Number, URL: p.HTMLURL}
}

// OpenPR returns the open pull request from head into base, and opens one when
// there's none: a re-run pushes to the same branch, so it reuses the one it opened.
func (c *Client) OpenPR(ctx context.Context, base, head, title, body string) (*PR, error) {
	existing, err := c.findOpenPR(ctx, base, head)
	if err != nil {
		return nil, err
	}
	if existing != nil {
		return existing, nil
	}

	var out string
	if c.Kind == GitLab {
		out, err = c.api(ctx, "POST", c.projectPath()+"/merge_requests",
			str("source_branch", head), str("target_branch", base),
			str("title", title), str("description", body))
	} else {
		out, err = c.api(ctx, "POST", "repos/"+c.RepoName()+"/pulls",
			str("head", head), str("base", base), str("title", title), str("body", body))
	}
	if err != nil {
		return nil, err
	}

	var created pullRequest
	if err := json.Unmarshal([]byte(out), &created); err != nil {
		return nil, fmt.Errorf("reading the new %s: %w", c.PRWord(), err)
	}
	pr := created.pr()
	if pr.Number == 0 || pr.URL == "" {
		return nil, fmt.Errorf("%s didn't return the new %s", c.CLI(), c.PRWord())
	}
	return pr, nil
}

func (c *Client) findOpenPR(ctx context.Context, base, head string) (*PR, error) {
	var path string
	switch c.Kind {
	case GitLab:
		path = c.projectPath() + "/merge_requests?state=opened&source_branch=" + url.QueryEscape(head) +
			"&target_branch=" + url.QueryEscape(base)
	case Gitea:
		// Gitea can't filter by branch; the open PRs of a config repo are few.
		path = "repos/" + c.RepoName() + "/pulls?state=open&limit=50"
	case GitHub:
		path = "repos/" + c.RepoName() + "/pulls?state=open&head=" + url.QueryEscape(c.Owner+":"+head) +
			"&base=" + url.QueryEscape(base)
	}

	out, err := c.api(ctx, "", path)
	if err != nil {
		return nil, err
	}
	open, err := decodeArrays[pullRequest](out)
	if err != nil {
		return nil, fmt.Errorf("reading the open %ss: %w", c.PRWord(), err)
	}
	for _, p := range open {
		// GitHub and GitLab filtered already; Gitea's list has every open PR.
		if c.Kind == Gitea && (p.Head.Ref != head || p.Base.Ref != base) {
			continue
		}
		return p.pr(), nil
	}
	return nil, nil
}

// mergeRetries and mergeRetryDelay cover GitLab refusing a merge for the few
// seconds it spends checking a new merge request. Vars so tests don't wait.
var (
	mergeRetries    = 6
	mergeRetryDelay = 5 * time.Second
)

// MergePR merges the pull request with a merge commit.
func (c *Client) MergePR(ctx context.Context, pr *PR) error {
	number := strconv.Itoa(pr.Number)
	merge := func() error {
		var err error
		switch c.Kind {
		case GitLab:
			_, err = c.api(ctx, "PUT", c.projectPath()+"/merge_requests/"+number+"/merge")
		case Gitea:
			_, err = c.api(ctx, "POST", "repos/"+c.RepoName()+"/pulls/"+number+"/merge", str("Do", "merge"))
		case GitHub:
			_, err = c.api(ctx, "PUT", "repos/"+c.RepoName()+"/pulls/"+number+"/merge",
				str("merge_method", "merge"))
		}
		return err
	}

	err := merge()
	// Only GitLab's "still checking" is worth waiting out; a conflict, a missing
	// permission or a protected branch says no again.
	for attempt := 1; err != nil && c.Kind == GitLab && attempt < mergeRetries && c.stillChecking(ctx, number); attempt++ {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(mergeRetryDelay):
		}
		err = merge()
	}
	return err
}

// stillChecking reports whether GitLab is still working out if the merge request can merge.
func (c *Client) stillChecking(ctx context.Context, number string) bool {
	out, err := c.api(ctx, "", c.projectPath()+"/merge_requests/"+number)
	if err != nil {
		return false
	}
	var mr struct {
		MergeStatus         string `json:"merge_status"`
		DetailedMergeStatus string `json:"detailed_merge_status"`
	}
	if json.Unmarshal([]byte(out), &mr) != nil {
		return false
	}
	switch mr.DetailedMergeStatus {
	case "checking", "unchecked", "preparing":
		return true
	}
	return mr.MergeStatus == "checking" || mr.MergeStatus == "unchecked"
}

// PRState reads whether the pull request is open, merged or closed unmerged.
func (c *Client) PRState(ctx context.Context, pr *PR) (PRState, error) {
	number := strconv.Itoa(pr.Number)
	path := "repos/" + c.RepoName() + "/pulls/" + number
	if c.Kind == GitLab {
		path = c.projectPath() + "/merge_requests/" + number
	}

	out, err := c.api(ctx, "", path)
	if err != nil {
		return PROpen, err
	}
	var p pullRequest
	if err := json.Unmarshal([]byte(out), &p); err != nil {
		return PROpen, fmt.Errorf("reading the %s: %w", c.PRWord(), err)
	}

	switch {
	case p.Merged || p.State == "merged":
		return PRMerged, nil
	case p.State == "closed":
		return PRClosed, nil
	default:
		return PROpen, nil
	}
}
