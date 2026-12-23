package gh

import (
	"context"
	"fmt"
	"net/http"
	"regexp"
	"strconv"
	"strings"
)

// Answer is GitHub's answer to a conditional REST request.
type Answer struct {
	// NotModified is true when GitHub answered 304 Not Modified, which
	// costs no rate limit. Body is then empty and ETag is the ETag sent.
	NotModified bool
	Body        []byte
	ETag        string
	// Next is the URL of the next page, or "".
	Next string
}

// Conditional sends a GET request for path on host with gh api, with
// If-None-Match: etag when etag is set. path can be a URL, such as an
// Answer's Next.
func (g GH) Conditional(ctx context.Context, host, path, etag string) (Answer, error) {
	args := []string{"api", "--hostname", host, "--include"}
	if etag != "" {
		args = append(args, "-H", "If-None-Match: "+etag)
	}
	args = append(args, path)
	out, err := g.run(ctx, call{}, args...)
	status, header, body, ok := parseResponse(out)
	switch {
	case !ok && err != nil:
		return Answer{}, wrap([]string{"api", path}, err)
	case !ok:
		return Answer{}, fmt.Errorf("gh api %s: the answer lacks an HTTP status line", path)
	case status == http.StatusNotModified:
		return Answer{NotModified: true, ETag: etag}, nil
	case status != http.StatusOK:
		return Answer{}, fmt.Errorf("gh api %s: HTTP %d: %s", path, status, strings.TrimSpace(string(body)))
	}
	return Answer{Body: body, ETag: header.Get("ETag"), Next: nextLink(header.Get("Link"))}, nil
}

// parseResponse splits gh api --include's output into its status, headers
// and body.
func parseResponse(out []byte) (status int, header http.Header, body []byte, ok bool) {
	text := strings.ReplaceAll(string(out), "\r\n", "\n")
	head, rest, _ := strings.Cut(text, "\n\n")
	lines := strings.Split(head, "\n")
	fields := strings.Fields(lines[0])
	if len(fields) < 2 || !strings.HasPrefix(fields[0], "HTTP/") {
		return 0, nil, nil, false
	}
	status, err := strconv.Atoi(fields[1])
	if err != nil {
		return 0, nil, nil, false
	}
	header = http.Header{}
	for _, l := range lines[1:] {
		if k, v, found := strings.Cut(l, ":"); found {
			header.Add(strings.TrimSpace(k), strings.TrimSpace(v))
		}
	}
	return status, header, []byte(rest), true
}

var nextRE = regexp.MustCompile(`<([^>]+)>;\s*rel="next"`)

// nextLink reads the next page's URL from a Link header.
func nextLink(link string) string {
	if m := nextRE.FindStringSubmatch(link); m != nil {
		return m[1]
	}
	return ""
}
