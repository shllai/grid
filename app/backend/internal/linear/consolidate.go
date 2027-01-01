package linear

import (
	"fmt"
	"net/url"
	"regexp"
	"strings"

	"grid/internal/validate"
)

// ConsolidationMode is the closed set of issue consolidation modes.
type ConsolidationMode string

const (
	ConsolidationModeDuplicate ConsolidationMode = "duplicate"
	ConsolidationModeSupersede ConsolidationMode = "supersede"
)

// ParseConsolidationMode validates and normalizes a ConsolidationMode value.
func ParseConsolidationMode(raw string) (ConsolidationMode, error) {
	switch ConsolidationMode(strings.ToLower(strings.TrimSpace(raw))) {
	case ConsolidationModeDuplicate:
		return ConsolidationModeDuplicate, nil
	case ConsolidationModeSupersede:
		return ConsolidationModeSupersede, nil
	default:
		return "", fmt.Errorf("invalid consolidation mode %q (valid: duplicate, supersede)", raw)
	}
}

var extractURLRe = regexp.MustCompile(`https?://[^\s<>\]"'\x60]+`)

// ExtractURLs extracts deduplicated http:// and https:// URLs in first-seen
// order from texts, trimming trailing Markdown/prose punctuation while
// preserving balanced parentheses inside URLs.
func ExtractURLs(texts ...string) []string {
	seen := make(map[string]bool)
	var out []string
	for _, txt := range texts {
		for _, match := range extractURLRe.FindAllString(txt, -1) {
			u := trimTrailingURLPunctuation(match)
			if u == "" {
				continue
			}
			parsed, err := url.Parse(u)
			if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
				continue
			}
			if !seen[u] {
				seen[u] = true
				out = append(out, u)
			}
		}
	}
	return out
}

func trimTrailingURLPunctuation(raw string) string {
	s := raw
	for len(s) > 0 {
		last := s[len(s)-1]
		switch last {
		case ']', '>', '.', ',', ';', '\'', '"':
			s = s[:len(s)-1]
		case ')':
			if strings.Count(s, ")") > strings.Count(s, "(") {
				s = s[:len(s)-1]
				continue
			}
			return s
		default:
			return s
		}
	}
	return s
}

// PreservedConsolidationURLs returns deduplicated http(s) URLs found in
// source's description and comments that are not already present in target's
// description, comments, or the source/target issue URLs themselves.
func PreservedConsolidationURLs(source, target Issue) []string {
	sourceTexts := make([]string, 0, 1+len(source.Comments))
	sourceTexts = append(sourceTexts, source.Description)
	for _, c := range source.Comments {
		sourceTexts = append(sourceTexts, c.Body)
	}
	candidates := ExtractURLs(sourceTexts...)
	if len(candidates) == 0 {
		return nil
	}

	targetTexts := make([]string, 0, 3+len(target.Comments))
	targetTexts = append(targetTexts, target.Description, target.URL, source.URL)
	for _, c := range target.Comments {
		targetTexts = append(targetTexts, c.Body)
	}
	existing := make(map[string]bool)
	for _, u := range ExtractURLs(targetTexts...) {
		existing[u] = true
	}

	var preserved []string
	for _, u := range candidates {
		if !existing[u] {
			preserved = append(preserved, u)
		}
	}
	return preserved
}

// FormatTargetLine formats a pre-mutation human-readable target summary line:
// `target: account=<org> (<name>) · team=<KEY> (<name>) · project=<name> (<slug>)`.
func FormatTargetLine(t TargetContext) string {
	var parts []string

	acct := strings.TrimSpace(t.Account)
	orgName := strings.TrimSpace(t.OrgName)
	switch {
	case acct != "" && orgName != "" && !strings.EqualFold(acct, orgName):
		parts = append(parts, fmt.Sprintf("account=%s (%s)", acct, orgName))
	case acct != "":
		parts = append(parts, fmt.Sprintf("account=%s", acct))
	case orgName != "":
		parts = append(parts, fmt.Sprintf("account=%s", orgName))
	default:
		parts = append(parts, "account=(default)")
	}

	teamKey := strings.TrimSpace(t.TeamKey)
	teamName := strings.TrimSpace(t.TeamName)
	switch {
	case teamKey != "" && teamName != "" && !strings.EqualFold(teamKey, teamName):
		parts = append(parts, fmt.Sprintf("team=%s (%s)", teamKey, teamName))
	case teamKey != "":
		parts = append(parts, fmt.Sprintf("team=%s", teamKey))
	case teamName != "":
		parts = append(parts, fmt.Sprintf("team=%s", teamName))
	}

	projName := strings.TrimSpace(t.ProjectName)
	projSlug := strings.TrimSpace(t.ProjectSlug)
	switch {
	case projName != "" && projSlug != "":
		parts = append(parts, fmt.Sprintf("project=%s (%s)", projName, projSlug))
	case projName != "":
		parts = append(parts, fmt.Sprintf("project=%s", projName))
	case projSlug != "":
		parts = append(parts, fmt.Sprintf("project=%s", projSlug))
	default:
		parts = append(parts, "project=(none)")
	}

	return "target: " + strings.Join(parts, " · ")
}

func formatIssueRef(key, rawURL, title string) string {
	k := strings.TrimSpace(key)
	u := strings.TrimSpace(rawURL)
	t := strings.TrimSpace(title)
	ref := k
	if u != "" {
		ref = fmt.Sprintf("[%s](%s)", k, u)
	}
	if t != "" {
		return ref + ": " + t
	}
	return ref
}

func consolidationTargetVerb(mode ConsolidationMode) string {
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		return "Consolidated duplicate"
	case ConsolidationModeSupersede:
		return "Superseded"
	}
	return "Consolidated duplicate"
}

func consolidationSourceVerb(mode ConsolidationMode) string {
	//exhaustive:enforce
	switch mode {
	case ConsolidationModeDuplicate:
		return "Duplicate of"
	case ConsolidationModeSupersede:
		return "Superseded by"
	}
	return "Duplicate of"
}

// ConsolidationTargetHeadingPrefix returns the stable heading prefix used for
// idempotency detection on the canonical/replacement issue.
func ConsolidationTargetHeadingPrefix(mode ConsolidationMode, sourceKey, sourceURL string) string {
	verb := consolidationTargetVerb(mode)
	k := strings.TrimSpace(sourceKey)
	u := strings.TrimSpace(sourceURL)
	if u != "" {
		return fmt.Sprintf("%s [%s](%s)", verb, k, u)
	}
	return fmt.Sprintf("%s %s", verb, k)
}

// ConsolidationSourceHeadingPrefix returns the stable heading prefix used for
// idempotency detection on the source/old issue.
func ConsolidationSourceHeadingPrefix(mode ConsolidationMode, targetKey, targetURL string) string {
	verb := consolidationSourceVerb(mode)
	k := strings.TrimSpace(targetKey)
	u := strings.TrimSpace(targetURL)
	if u != "" {
		return fmt.Sprintf("%s [%s](%s)", verb, k, u)
	}
	return fmt.Sprintf("%s %s", verb, k)
}

// FormatConsolidationTargetComment formats the link-preserving consolidation
// comment posted on the canonical (duplicate) or replacement (supersede) issue.
func FormatConsolidationTargetComment(mode ConsolidationMode, sourceKey, sourceURL, sourceTitle, reason string, preservedLinks []string, blocks, blockedBy, related []string) string {
	verb := consolidationTargetVerb(mode)
	var b strings.Builder
	b.WriteString(verb)
	b.WriteByte(' ')
	b.WriteString(formatIssueRef(sourceKey, sourceURL, sourceTitle))

	if r := strings.TrimSpace(reason); r != "" {
		fmt.Fprintf(&b, "\n- Reason: %s", r)
	}
	if len(preservedLinks) > 0 {
		b.WriteString("\n- Preserved links:")
		for _, link := range preservedLinks {
			fmt.Fprintf(&b, "\n  - %s", link)
		}
	}
	if len(blocks) > 0 || len(blockedBy) > 0 || len(related) > 0 {
		b.WriteString("\n- Source relations:")
		if len(blocks) > 0 {
			fmt.Fprintf(&b, "\n  - blocks: %s", strings.Join(blocks, ", "))
		}
		if len(blockedBy) > 0 {
			fmt.Fprintf(&b, "\n  - blocked_by: %s", strings.Join(blockedBy, ", "))
		}
		if len(related) > 0 {
			fmt.Fprintf(&b, "\n  - related: %s", strings.Join(related, ", "))
		}
	}
	return b.String()
}

// FormatConsolidationSourceComment formats the audit comment posted on the
// duplicate or superseded source issue.
func FormatConsolidationSourceComment(mode ConsolidationMode, targetKey, targetURL, targetTitle, reason string) string {
	verb := consolidationSourceVerb(mode)
	var b strings.Builder
	b.WriteString(verb)
	b.WriteByte(' ')
	b.WriteString(formatIssueRef(targetKey, targetURL, targetTitle))
	if r := strings.TrimSpace(reason); r != "" {
		fmt.Fprintf(&b, "\n- Reason: %s", r)
	}
	return b.String()
}

// HasCommentPrefix reports whether any comment in comments begins with prefix
// (after trimming surrounding whitespace).
func HasCommentPrefix(comments []Comment, prefix string) (Comment, bool) {
	want := strings.TrimSpace(prefix)
	if want == "" {
		return Comment{}, false
	}
	for _, c := range comments {
		if strings.HasPrefix(strings.TrimSpace(c.Body), want) {
			return c, true
		}
	}
	return Comment{}, false
}

// ExtractSupersededBy returns the replacement issue key when iss is in
// Canceled state and carries a structured supersession comment beginning with
// SupersededCommentPrefix ("Superseded by <KEY>" or "Superseded by [<KEY>](url)").
// Returns "" for non-canceled issues or ordinary canceled issues so
// superseded work is distinguished without custom Linear workflow states.
func ExtractSupersededBy(iss Issue) string {
	if iss.CanonicalState != StateCanceled {
		return ""
	}
	var (
		bestIdx = -1
		bestKey string
	)
	for i := range iss.Comments {
		key := parseSupersededKeyFromComment(iss.Comments[i].Body)
		if key == "" {
			continue
		}
		if bestIdx == -1 || commentLaterOrEqual(iss.Comments[i], iss.Comments[bestIdx]) {
			bestIdx = i
			bestKey = key
		}
	}
	return bestKey
}

func parseSupersededKeyFromComment(body string) string {
	trimmed := strings.TrimSpace(body)
	rest, ok := strings.CutPrefix(trimmed, SupersededCommentPrefix)
	if !ok {
		return ""
	}
	rest = strings.TrimSpace(rest)
	if rest == "" {
		return ""
	}
	var rawKey string
	if strings.HasPrefix(rest, "[") {
		end := strings.IndexByte(rest, ']')
		if end <= 1 {
			return ""
		}
		rawKey = rest[1:end]
	} else {
		end := strings.IndexAny(rest, " \t\r\n:,;).]>")
		if end == -1 {
			rawKey = rest
		} else {
			rawKey = rest[:end]
		}
	}
	rawKey = strings.ToUpper(strings.TrimSpace(rawKey))
	if validate.ValidateIssueKey(rawKey) != "" {
		return ""
	}
	return rawKey
}
