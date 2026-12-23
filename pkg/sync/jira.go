package sync

import (
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"strings"
	"time"

	"github.com/abcubed3/okf/pkg/bundle"
	jira "github.com/ctreminiom/go-atlassian/v2/jira/v3"
	"github.com/ctreminiom/go-atlassian/v2/pkg/infra/models"
	"go.yaml.in/yaml/v4"
)

const jiraMaxDescriptionBytes = 32 * 1024 // 32 KB

type JiraConnector struct {
	state  *StateManager
	config *JiraConfig
	client *rateLimitedClient
	sdk    *jira.Client
	now    func() time.Time
}

func (c *JiraConnector) nowUTC() time.Time {
	if c.now != nil {
		return c.now().UTC()
	}
	return time.Now().UTC()
}

func NewJiraConnector(state *StateManager) *JiraConnector {
	return &JiraConnector{
		state: state,
	}
}

func (c *JiraConnector) Name() string {
	return "jira"
}

func (c *JiraConnector) Initialize(ctx context.Context, cfg *Config) error {
	if cfg.Connectors.Jira == nil {
		return fmt.Errorf("jira configuration missing")
	}
	c.config = cfg.Connectors.Jira
	if strings.TrimSpace(c.config.Token) == "" {
		return fmt.Errorf("jira token is required (set connectors.jira.token or OKF_JIRA_TOKEN)")
	}
	if strings.TrimSpace(c.config.ProjectKey) == "" && strings.TrimSpace(c.config.JQL) == "" {
		return fmt.Errorf("jira requires project_key or jql in configuration")
	}
	site := strings.TrimRight(c.config.BaseURL, "/")
	site = strings.TrimSuffix(site, "/rest/api/3")
	if site == "" {
		if strings.TrimSpace(c.config.Domain) == "" {
			return fmt.Errorf("jira domain is required")
		}
		domain := strings.TrimPrefix(strings.TrimPrefix(c.config.Domain, "https://"), "http://")
		domain = strings.TrimRight(domain, "/")
		if !strings.Contains(domain, ".") {
			domain += ".atlassian.net"
		}
		site = "https://" + domain
	}
	if c.client == nil {
		c.client = newRateLimitedClient(nil, 5.0)
	}
	sdk, err := jira.New(c.client, site)
	if err != nil {
		return fmt.Errorf("failed to initialize jira SDK client: %w", err)
	}
	if c.config.Email != "" {
		sdk.Auth.SetBasicAuth(c.config.Email, c.config.Token)
	} else {
		sdk.Auth.SetBearerToken(c.config.Token)
	}
	c.sdk = sdk
	return nil
}

func (c *JiraConnector) Push(ctx context.Context, concepts []*bundle.Concept) error {
	if c.config == nil || c.sdk == nil {
		return nil
	}

	allowCreate := c.config.PushNew || c.config.Include.HasRules()

	for _, concept := range concepts {
		extID := c.state.GetExternalID(concept.ID, c.Name())
		if extID == "" && !allowCreate {
			log.Printf("[jira] Skipping new untracked concept %s (set push_new: true or include filter to create Jira issues)", concept.ID)
			continue
		}

		adf, err := buildJiraADF(concept)
		if err != nil {
			log.Printf("[jira] Failed to serialize %s: %v", concept.ID, err)
			continue
		}
		hash, _ := HashConcept(concept)
		summary := concept.Frontmatter.Title
		if summary == "" {
			summary = concept.ID
		}

		if extID == "" {
			if strings.TrimSpace(c.config.ProjectKey) == "" {
				log.Printf("[jira] Cannot create issue for %s without project_key", concept.ID)
				continue
			}
			issueKey, updated, err := c.createIssue(ctx, concept.ID, summary, adf)
			if err != nil {
				log.Printf("[jira] Failed to create issue for %s: %v", concept.ID, err)
				continue
			}
			c.state.SetExternalID(concept.ID, c.Name(), issueKey)
			if hash != "" {
				c.state.SetContentHash(concept.ID, c.Name(), hash)
			}
			if updated != "" {
				c.state.SetRemoteRevision(concept.ID, c.Name(), updated)
			}
			continue
		}

		updated, err := c.updateIssue(ctx, extID, summary, adf)
		if err != nil {
			log.Printf("[jira] Failed to update issue %s (%s): %v", concept.ID, extID, err)
			continue
		}
		if hash != "" {
			c.state.SetContentHash(concept.ID, c.Name(), hash)
		}
		if updated != "" {
			c.state.SetRemoteRevision(concept.ID, c.Name(), updated)
		}
	}
	return nil
}

type jiraSearchJQLRequest struct {
	JQL           string   `json:"jql,omitempty"`
	MaxResults    int      `json:"maxResults,omitempty"`
	Fields        []string `json:"fields,omitempty"`
	Properties    []string `json:"properties,omitempty"`
	NextPageToken string   `json:"nextPageToken,omitempty"`
}

type jiraSearchJQLIssue struct {
	Key        string                    `json:"key,omitempty"`
	Fields     *models.IssueFieldsScheme `json:"fields,omitempty"`
	Properties map[string]any            `json:"properties,omitempty"`
}

type jiraSearchJQLResponse struct {
	Issues        []*jiraSearchJQLIssue `json:"issues,omitempty"`
	NextPageToken string                `json:"nextPageToken,omitempty"`
}

func (c *JiraConnector) Pull(ctx context.Context) ([]*bundle.Concept, error) {
	if c.config == nil || c.sdk == nil {
		return nil, nil
	}

	now := c.nowUTC()
	cutoff := incrementalCutoff(c.state, c.Name(), now)
	jql, sortedByUpdatedDesc := buildJiraPullJQL(c.config.ProjectKey, c.config.JQL, cutoff, now)

	var pulled []*bundle.Concept
	nextPageToken := ""
	for {
		payload := jiraSearchJQLRequest{
			JQL:           jql,
			MaxResults:    50,
			Fields:        []string{"summary", "description", "updated"},
			Properties:    []string{"okf_concept_id"},
			NextPageToken: nextPageToken,
		}
		req, err := c.sdk.NewRequest(ctx, http.MethodPost, "rest/api/3/search/jql", "", payload)
		if err != nil {
			return nil, fmt.Errorf("jira SearchJQL failed: %w", err)
		}
		res := new(jiraSearchJQLResponse)
		if _, err := c.sdk.Call(req, res); err != nil {
			return nil, fmt.Errorf("jira SearchJQL failed: %w", err)
		}

		reachedCutoff := false
		for _, issue := range res.Issues {
			if issue == nil {
				continue
			}

			if !cutoff.IsZero() && sortedByUpdatedDesc && issue.Fields != nil && issue.Fields.Updated != nil {
				issueTime := time.Time(*issue.Fields.Updated)
				if !issueTime.IsZero() && issueTime.Before(cutoff) {
					reachedCutoff = true
					break
				}
			}

			conceptID := c.state.FindConceptByExternalID(c.Name(), issue.Key)
			if conceptID == "" {
				if issue.Properties != nil {
					if val, ok := issue.Properties["okf_concept_id"]; ok {
						conceptID = extractJiraConceptID(val)
					}
				} else {
					conceptID = c.getIssueConceptID(ctx, issue.Key)
				}
			}
			if conceptID == "" {
				continue
			}

			updated := ""
			var descNode *models.CommentNodeScheme
			if issue.Fields != nil {
				updated = formatJiraDateTime(issue.Fields.Updated)
				descNode = issue.Fields.Description
			}
			if updated != "" && c.state.GetRemoteRevision(conceptID, c.Name()) == updated {
				continue
			}

			rawDoc := extractJiraADFMarkdown(descNode)
			concept, _, parseErr := ParseConceptEnvelope(conceptID, "", rawDoc)
			if parseErr != nil {
				log.Printf("[jira] Quarantine %s (%s): malformed okf-frontmatter YAML: %v", conceptID, issue.Key, parseErr)
				continue
			}
			c.state.SetExternalID(conceptID, c.Name(), issue.Key)
			if updated != "" {
				c.state.SetRemoteRevision(conceptID, c.Name(), updated)
			}
			pulled = append(pulled, concept)
		}

		if reachedCutoff || res.NextPageToken == "" {
			break
		}
		nextPageToken = res.NextPageToken
	}

	return pulled, nil
}

func buildJiraPullJQL(projectKey, customJQL string, cutoff, now time.Time) (string, bool) {
	mins, hasCutoff := relativeLookbackMinutes(cutoff, now)
	trimmed := strings.TrimSpace(customJQL)
	if trimmed == "" {
		if !hasCutoff {
			return fmt.Sprintf(`project = "%s" ORDER BY updated DESC`, projectKey), true
		}
		return fmt.Sprintf(`project = "%s" AND updated >= "-%dm" ORDER BY updated DESC`, projectKey, mins), true
	}

	filterPart, orderByPart := splitJQLOrderBy(trimmed)
	sortedByUpdatedDesc := isJQLOrderByUpdatedDesc(orderByPart)
	if !hasCutoff {
		return trimmed, sortedByUpdatedDesc
	}

	cutoffClause := fmt.Sprintf(`updated >= "-%dm"`, mins)
	var out string
	if filterPart == "" {
		out = cutoffClause
	} else {
		out = fmt.Sprintf("(%s) AND %s", filterPart, cutoffClause)
	}
	if orderByPart != "" {
		out += " " + orderByPart
	}
	return out, sortedByUpdatedDesc
}

func splitJQLOrderBy(jql string) (string, string) {
	var inSingle, inDouble, escaped bool
	parenDepth := 0

	for i := 0; i < len(jql); i++ {
		ch := jql[i]
		if escaped {
			escaped = false
			continue
		}
		if inSingle {
			if ch == '\\' {
				escaped = true
			} else if ch == '\'' {
				inSingle = false
			}
			continue
		}
		if inDouble {
			if ch == '\\' {
				escaped = true
			} else if ch == '"' {
				inDouble = false
			}
			continue
		}

		switch ch {
		case '\'':
			inSingle = true
		case '"':
			inDouble = true
		case '(':
			parenDepth++
		case ')':
			if parenDepth > 0 {
				parenDepth--
			}
		default:
			if parenDepth != 0 {
				continue
			}
			if i > 0 && !isJQLWordBoundary(jql[i-1]) {
				continue
			}
			if !hasFoldPrefix(jql[i:], "ORDER") {
				continue
			}
			j := i + len("ORDER")
			wsStart := j
			for j < len(jql) && isASCIIWhitespace(jql[j]) {
				j++
			}
			if j == wsStart || !hasFoldPrefix(jql[j:], "BY") {
				continue
			}
			afterBy := j + len("BY")
			if afterBy < len(jql) && !isASCIIWhitespace(jql[afterBy]) {
				continue
			}
			return strings.TrimSpace(jql[:i]), strings.TrimSpace(jql[i:])
		}
	}
	return strings.TrimSpace(jql), ""
}

func isJQLWordBoundary(b byte) bool {
	return isASCIIWhitespace(b) || b == ')'
}

func isASCIIWhitespace(b byte) bool {
	return b == ' ' || b == '\t' || b == '\n' || b == '\r'
}

func hasFoldPrefix(s, prefix string) bool {
	return len(s) >= len(prefix) && strings.EqualFold(s[:len(prefix)], prefix)
}

func isJQLOrderByUpdatedDesc(orderBy string) bool {
	if orderBy == "" {
		return false
	}
	fields := strings.Fields(orderBy)
	if len(fields) < 4 || !strings.EqualFold(fields[0], "ORDER") || !strings.EqualFold(fields[1], "BY") {
		return false
	}
	rest := strings.TrimSpace(strings.Join(fields[2:], " "))
	firstTerm, _, _ := strings.Cut(rest, ",")
	termFields := strings.Fields(firstTerm)
	return len(termFields) == 2 && strings.EqualFold(termFields[0], "updated") && strings.EqualFold(termFields[1], "DESC")
}

func (c *JiraConnector) createIssue(ctx context.Context, conceptID, summary string, adf *models.CommentNodeScheme) (string, string, error) {
	payload := &models.IssueScheme{
		Fields: &models.IssueFieldsScheme{
			Project:     &models.ProjectScheme{Key: c.config.ProjectKey},
			IssueType:   &models.IssueTypeScheme{Name: "Task"},
			Summary:     truncateRunes(summary, 255),
			Description: adf,
		},
	}
	res, _, err := c.sdk.Issue.Create(ctx, payload, nil)
	if err != nil {
		return "", "", err
	}
	_, _ = c.sdk.Issue.Property.Set(ctx, res.Key, "okf_concept_id", map[string]string{"concept_id": conceptID})

	meta, _, err := c.sdk.Issue.Get(ctx, res.Key, []string{"updated"}, nil)
	updated := ""
	if err == nil && meta != nil && meta.Fields != nil {
		updated = formatJiraDateTime(meta.Fields.Updated)
	}
	return res.Key, updated, nil
}

func (c *JiraConnector) updateIssue(ctx context.Context, issueKey, summary string, adf *models.CommentNodeScheme) (string, error) {
	payload := &models.IssueScheme{
		Fields: &models.IssueFieldsScheme{
			Summary:     truncateRunes(summary, 255),
			Description: adf,
		},
	}
	if _, err := c.sdk.Issue.Update(ctx, issueKey, false, payload, nil, nil); err != nil {
		return "", err
	}
	meta, _, err := c.sdk.Issue.Get(ctx, issueKey, []string{"updated"}, nil)
	if err == nil && meta != nil && meta.Fields != nil {
		return formatJiraDateTime(meta.Fields.Updated), nil
	}
	return "", nil
}

func formatJiraDateTime(dt *models.DateTimeScheme) string {
	if dt == nil {
		return ""
	}
	t := time.Time(*dt)
	if t.IsZero() {
		return ""
	}
	return t.UTC().Format(time.RFC3339Nano)
}

func extractJiraConceptID(val any) string {
	switch v := val.(type) {
	case string:
		return strings.TrimSpace(v)
	case map[string]any:
		if s, ok := v["concept_id"].(string); ok {
			return strings.TrimSpace(s)
		}
	}
	return ""
}

func (c *JiraConnector) getIssueConceptID(ctx context.Context, issueKey string) string {
	prop, _, err := c.sdk.Issue.Property.Get(ctx, issueKey, "okf_concept_id")
	if err != nil || prop == nil || prop.Value == nil {
		return ""
	}
	if s := extractJiraConceptID(prop.Value); s != "" {
		return s
	}
	raw, err := json.Marshal(prop.Value)
	if err != nil {
		return ""
	}
	var val struct {
		ConceptID string `json:"concept_id"`
	}
	if err := json.Unmarshal(raw, &val); err != nil {
		return ""
	}
	return strings.TrimSpace(val.ConceptID)
}

func buildJiraADF(concept *bundle.Concept) (*models.CommentNodeScheme, error) {
	fmBytes, err := yaml.Marshal(concept.Frontmatter)
	if err != nil {
		return nil, err
	}
	fmText := strings.TrimSpace(string(fmBytes))
	bodyText := strings.TrimSpace(concept.Body)

	// Enforce Jira's ~32 KB description cap on body text while preserving okf-frontmatter.
	budget := max(jiraMaxDescriptionBytes-len(fmText)-512, 0)
	if len(bodyText) > budget {
		const notice = "\n\n[truncated to fit Jira 32 KB limit]"
		if budget > len(notice) {
			bodyText = bodyText[:budget-len(notice)] + notice
		} else {
			bodyText = ""
		}
	}

	doc := &models.CommentNodeScheme{
		Version: 1,
		Type:    "doc",
		Content: []*models.CommentNodeScheme{
			{
				Type:  "codeBlock",
				Attrs: map[string]any{"language": "yaml"},
				Content: []*models.CommentNodeScheme{
					{Type: "text", Text: fmText},
				},
			},
		},
	}
	if bodyText != "" {
		doc.AppendNode(&models.CommentNodeScheme{
			Type: "paragraph",
			Content: []*models.CommentNodeScheme{
				{Type: "text", Text: bodyText},
			},
		})
	}
	return doc, nil
}

func extractJiraADFMarkdown(doc *models.CommentNodeScheme) string {
	if doc == nil {
		return ""
	}
	var sb strings.Builder
	for _, node := range doc.Content {
		if node == nil {
			continue
		}
		var txt strings.Builder
		for _, child := range node.Content {
			if child != nil {
				txt.WriteString(child.Text)
			}
		}
		s := txt.String()
		if node.Type == "codeBlock" && (strings.Contains(s, "type:") || strings.Contains(s, "okf_version:")) {
			sb.WriteString(okfFrontmatterFence + "\n")
			sb.WriteString(strings.TrimSpace(s) + "\n```\n\n")
			continue
		}
		if s != "" {
			sb.WriteString(s + "\n\n")
		}
	}
	return sb.String()
}
