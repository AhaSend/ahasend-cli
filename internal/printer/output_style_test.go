package printer

import (
	"bytes"
	"encoding/json"
	"io"
	"os"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/AhaSend/ahasend-go/models/common"
	"github.com/AhaSend/ahasend-go/models/responses"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/AhaSend/ahasend-cli/internal/webhooks"
)

var (
	styleTime   = time.Date(2026, time.September, 10, 8, 30, 0, 0, time.UTC)
	styleID     = uuid.MustParse("aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa")
	styleLongID = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	// styleURL is longer than any column the tables used to cut.
	styleURL = "https://hooks.example.com/inbound/a-path-long-enough-to-be-cut-in-a-table"
)

func styleDomain() responses.Domain {
	checked := styleTime
	return responses.Domain{
		ID: styleID, AccountID: styleID, Domain: "example.com", DNSValid: true,
		SendingType: "transactional", CreatedAt: styleTime, UpdatedAt: styleTime, LastDNSCheckAt: &checked,
	}
}

func styleMessage() responses.Message {
	delivered := styleTime
	return responses.Message{
		ID: styleID, AccountID: styleID, DomainID: styleID, Sender: "from@example.com",
		Recipient: "to@example.com", Subject: "Hello", Status: "delivered", Direction: "outgoing",
		MessageID: "<id@example.com>", CreatedAt: styleTime, UpdatedAt: styleTime,
		DeliveredAt: &delivered, RetainUntil: styleTime,
	}
}

func styleWebhook() responses.Webhook {
	called := styleTime
	return responses.Webhook{
		ID: styleID, Name: "Events", URL: styleURL, Enabled: true, OnDelivered: true, OnContactCreated: true,
		Origins: []string{"api", "system"}, Scope: "account", Domains: []string{"example.com"}, Secret: "whsec_secret",
		SuccessCount: 2, LastRequestAt: &called, CreatedAt: styleTime, UpdatedAt: styleTime,
	}
}

func styleRoute() responses.Route {
	called := styleTime
	return responses.Route{
		ID: styleID, Name: "Inbound", URL: styleURL, Recipient: "*@example.com", Enabled: true,
		Secret: "rsec_secret", LastRequestAt: &called, CreatedAt: styleTime, UpdatedAt: styleTime,
	}
}

func styleSuppression() responses.Suppression {
	return responses.Suppression{
		ID: styleID, Email: "user@example.com", Domain: "example.com", Reason: "bounce",
		CreatedAt: styleTime, ExpiresAt: styleTime,
	}
}

func styleSMTP() responses.SMTPCredential {
	return responses.SMTPCredential{
		ID: styleID, Name: "Relay", Username: "relay", Password: "smtp-password", Scope: "scoped",
		Domains: []string{"example.com", "news.example.com"}, CreatedAt: styleTime, UpdatedAt: styleTime,
	}
}

func styleAPIKey() responses.APIKey {
	used := styleTime
	secret := "sk_secret"
	domainID := styleID
	return responses.APIKey{
		ID: styleID, AccountID: styleID, Label: "Production", PublicKey: "pk_a_public_key_longer_than_twenty",
		SecretKey: &secret, IPAllowList: []string{"192.0.2.1"}, LastUsedAt: &used,
		CreatedAt: styleTime, UpdatedAt: styleTime,
		Scopes: []responses.APIKeyScope{
			{Scope: "messages:send:all", CreatedAt: styleTime, UpdatedAt: styleTime},
			{Scope: "domains:read", DomainID: &domainID, CreatedAt: styleTime, UpdatedAt: styleTime},
		},
	}
}

func styleSubAccount() responses.SubAccount {
	active := styleTime
	return responses.SubAccount{
		ID: styleID, ParentAccountID: styleID, Name: "Acme", Status: "active", Website: "acme.example",
		CreatedAt: styleTime, LastActivityAt: &active,
	}
}

func styleDeliveryTimes() *responses.DeliveryTimeStatisticsResponse {
	domain := "example.com"
	seconds := 1.5
	return &responses.DeliveryTimeStatisticsResponse{Data: []responses.DeliveryTimeStatistics{{
		FromTimestamp: styleTime, ToTimestamp: styleTime.Add(time.Hour), DeliveredCount: 3, AvgDeliveryTime: 2,
		DeliveryTimes: []responses.DeliveryTime{{RecipientDomain: &domain, DeliveryTime: &seconds}},
	}}}
}

// styleEmailStats returns email statistics of two hours with a row for
// each, or, broken down by domain, a row for each of two domains in the
// first hour.
func styleEmailStats(byDomain bool) *responses.EmailStatisticsResponse {
	counts := responses.EmailStatisticsTotals{
		ReceptionCount: 9, DeliveredCount: 8, BouncedCount: 1, SuppressedCount: 2,
		ComplainedCount: 1, UnsubscribedCount: 6, DeferredCount: 3, OpenedCount: 5, ClickedCount: 4,
	}
	stats := &responses.EmailStatisticsResponse{
		Object: "email_statistics", FromTime: styleTime, ToTime: styleTime.Add(2 * time.Hour), GroupBy: "hour",
		Totals: responses.EmailStatisticsTotals{
			ReceptionCount: 18, DeliveredCount: 16, BouncedCount: 2, SuppressedCount: 4,
			ComplainedCount: 2, UnsubscribedCount: 12, DeferredCount: 6, OpenedCount: 10, ClickedCount: 8,
		},
	}
	if !byDomain {
		for hour := range 2 {
			from := styleTime.Add(time.Duration(hour) * time.Hour)
			stats.Data = append(stats.Data, responses.EmailStatistics{
				FromTimestamp: from, ToTimestamp: from.Add(time.Hour), EmailStatisticsTotals: counts,
			})
		}
		return stats
	}
	breakdown := "domain"
	stats.Breakdown = &breakdown
	for _, name := range []string{"example.com", "example.org"} {
		stats.Data = append(stats.Data, responses.EmailStatistics{
			FromTimestamp: styleTime, ToTimestamp: styleTime.Add(time.Hour), SenderDomain: &name, EmailStatisticsTotals: counts,
		})
	}
	return stats
}

func renderWith(t *testing.T, format string, render func(ResponseHandler) error) string {
	t.Helper()
	var output bytes.Buffer
	require.NoError(t, render(testHandler(t, format, &output, os.Stderr)))
	return output.String()
}

func TestPrintersUseNoPlaceholderForMissingValues(t *testing.T) {
	placeholders := []string{
		"N/A", "Never", "Not yet", "Not configured", "Not generated", "None", "All domains",
		"Unknown", "[Not provided", uuid.Nil.String(),
	}
	for _, format := range []string{"table", "plain", "csv"} {
		for name, r := range renders() {
			if !r.sparse {
				continue
			}
			t.Run(format+"/"+name, func(t *testing.T) {
				output := renderWith(t, format, r.render)
				for _, placeholder := range placeholders {
					assert.NotContains(t, output, placeholder)
				}
			})
		}
	}
}

func TestPlainLeavesMissingValuesOut(t *testing.T) {
	for name, r := range renders() {
		if !r.sparse {
			continue
		}
		t.Run(name, func(t *testing.T) {
			output := renderWith(t, "plain", r.render)
			assert.NotRegexp(t, `(?m):[ \t]+$`, output, "no label without a value")
		})
	}
}

func TestDomainLastDNSCheckIsMissingInEveryFormat(t *testing.T) {
	domain := styleDomain()
	domain.LastDNSCheckAt = nil
	single := func(h ResponseHandler) error { return h.HandleSingleDomain(&domain, SingleConfig{}) }
	list := func(h ResponseHandler) error {
		return h.HandleDomainList(&responses.PaginatedDomainsResponse{Data: []responses.Domain{domain}}, ListConfig{})
	}

	assert.Contains(t, tableCells(renderWith(t, "table", single)), []string{"Last DNS Check", "-"})
	assert.NotContains(t, renderWith(t, "plain", single), "Last DNS Check")
	assert.NotContains(t, renderWith(t, "plain", list), "Last DNS Check")
	for _, render := range []func(ResponseHandler) error{single, list} {
		_, rows := readCSV(t, renderWith(t, "csv", render))
		assert.Equal(t, "", rows[0]["last_dns_check_at"])
	}
}

func TestZeroUUIDIsMissing(t *testing.T) {
	subAccount := styleSubAccount()
	subAccount.ParentAccountID = uuid.Nil
	render := func(h ResponseHandler) error { return h.HandleSingleSubAccount(&subAccount, SingleConfig{}) }

	assert.Contains(t, tableCells(renderWith(t, "table", render)), []string{"Parent Account ID", "-"})
	assert.NotContains(t, renderWith(t, "plain", render), "Parent Account ID")
	_, rows := readCSV(t, renderWith(t, "csv", render))
	assert.Equal(t, "", rows[0]["parent_account_id"])
}

func TestZeroTimeIsMissing(t *testing.T) {
	message := styleMessage()
	message.RetainUntil = time.Time{}
	render := func(h ResponseHandler) error { return h.HandleSingleMessage(&message, SingleConfig{}) }

	assert.Contains(t, tableCells(renderWith(t, "table", render)), []string{"Retain Until", "-"})
	assert.NotContains(t, renderWith(t, "plain", render), "Retain Until")
	_, rows := readCSV(t, renderWith(t, "csv", render))
	assert.Equal(t, "", rows[0]["retain_until"])
}

// TestEmptyIPAllowListReadsAnyForDisplay checks that a key without an IP
// allow list reads "any" in table and plain output, and that CSV output
// leaves the column empty, as it does every missing value.
func TestEmptyIPAllowListReadsAnyForDisplay(t *testing.T) {
	key := styleAPIKey()
	key.IPAllowList = nil
	render := func(h ResponseHandler) error {
		return h.HandleAPIKeyList(&responses.PaginatedAPIKeysResponse{Data: []responses.APIKey{key}}, ListConfig{})
	}
	single := func(h ResponseHandler) error { return h.HandleSingleAPIKey(&key, SingleConfig{}) }

	assert.Contains(t, tableCells(renderWith(t, "table", single)), []string{"IP Allow List", "any"})
	assert.Contains(t, renderWith(t, "plain", render), "\nIP Allow List: any\n")
	_, rows := readCSV(t, renderWith(t, "csv", render))
	assert.Equal(t, "", rows[0]["ip_allow_list"])
}

// TestNoDomainFilterReadsAllForDisplay checks that a webhook or an SMTP
// credential limited to no domain reads "all" in table and plain output, and
// that CSV output leaves the column empty.
func TestNoDomainFilterReadsAllForDisplay(t *testing.T) {
	webhook := styleWebhook()
	webhook.Domains = nil
	credential := styleSMTP()
	credential.Domains = nil
	renders := map[string]func(h ResponseHandler) error{
		"webhook": func(h ResponseHandler) error { return h.HandleSingleWebhook(&webhook, SingleConfig{}) },
		"smtp":    func(h ResponseHandler) error { return h.HandleSingleSMTP(&credential, SingleConfig{}) },
	}
	for name, render := range renders {
		t.Run(name, func(t *testing.T) {
			assert.Contains(t, tableCells(renderWith(t, "table", render)), []string{"Domains", "all"})
			assert.Contains(t, renderWith(t, "plain", render), "\nDomains: all\n")
			_, rows := readCSV(t, renderWith(t, "csv", render))
			assert.Equal(t, "", rows[0]["domains"])
		})
	}
}

// emoji matches the pictographs and dingbats the CLI's output used to carry.
var emoji = regexp.MustCompile(`[\x{1F300}-\x{1FAFF}\x{2600}-\x{27BF}\x{2B50}]`)

func TestPrintersWriteNoEmoji(t *testing.T) {
	for _, format := range []string{"table", "plain"} {
		for name, r := range renders() {
			t.Run(format+"/"+name, func(t *testing.T) {
				assert.NotRegexp(t, emoji, renderWith(t, format, r.render))
			})
		}
	}
}

func TestListTablesShowFullIDsAndValues(t *testing.T) {
	route, key := styleRoute(), styleAPIKey()
	route.ID, key.ID = uuid.MustParse(styleLongID), uuid.MustParse(styleLongID)
	key.Scopes = append(key.Scopes, responses.APIKeyScope{Scope: "webhooks:write:all"})

	routes := renderWith(t, "table", func(h ResponseHandler) error {
		return h.HandleRouteList(&responses.PaginatedRoutesResponse{Data: []responses.Route{route}}, ListConfig{})
	})
	keys := renderWith(t, "table", func(h ResponseHandler) error {
		return h.HandleAPIKeyList(&responses.PaginatedAPIKeysResponse{Data: []responses.APIKey{key}}, ListConfig{})
	})

	assert.Equal(t, []string{"Inbound", styleLongID, styleURL}, tableCells(routes)[1][:3])
	assert.Equal(t, []string{"Production", styleLongID, key.PublicKey,
		"messages:send:all, domains:read, webhooks:write:all"}, tableCells(keys)[1][:4])
	assert.NotContains(t, routes+keys, "...")
}

// everyList renders a page of count items of each list command, pointing to
// a next and a previous page, the way the list commands configure it.
func everyList(count int) map[string]func(ResponseHandler) error {
	next, previous := "next-page", "previous-page"
	paged := common.PaginationInfo{HasMore: true, NextCursor: &next, PreviousCursor: &previous}
	forward := paged
	config := ListConfig{SuccessMessage: "Retrieved", EmptyMessage: "None found"}

	contacts := contactListFixture()
	contacts.Data = repeat(contacts.Data[0], count)
	contacts.Pagination = responses.ContactPagination(paged)
	lists := listsPageFixture()
	lists.Data = repeat(lists.Data[0], count)
	lists.Pagination = responses.ContactPagination(paged)
	members := embeddedMembersFixture()
	members.Data = repeat(responses.ListContact{Email: "member@example.com", ContactID: styleID}, count)
	members.Pagination = responses.ContactPagination(paged)
	memberships := embeddedMembersFixture()
	memberships.Data = repeat(responses.ListContact{ListID: styleID, List: &responses.EmbeddedContactList{Name: "Newsletter"}}, count)
	memberships.Pagination = responses.ContactPagination(paged)
	segments := segmentsPageFixture()
	segments.Data = repeat(segments.Data[0], count)
	segments.Pagination = responses.ContactPagination(paged)
	segmentMembers := segmentMembersPageFixture()
	segmentMembers.Data = repeat(segmentMembers.Data[0], count)
	segmentMembers.Pagination = responses.ContactPagination(paged)
	templates := templatesPageFixture()
	templates.Data = repeat(templates.Data[0], count)
	templates.Pagination = paged
	campaigns := campaignsPageFixture()
	campaigns.Data = repeat(campaigns.Data[0], count)
	campaigns.Pagination = paged
	recipients := campaignRecipientsPageFixture()
	recipients.Data = repeat(recipients.Data[0], count)
	recipients.Pagination = paged
	campaignTemplates := campaignTemplatesPageFixture()
	campaignTemplates.Data = repeat(campaignTemplates.Data[0], count)
	campaignTemplates.Pagination = paged

	return map[string]func(ResponseHandler) error{
		"domains": func(h ResponseHandler) error {
			return h.HandleDomainList(&responses.PaginatedDomainsResponse{Data: repeat(styleDomain(), count), Pagination: forward}, config)
		},
		"messages": func(h ResponseHandler) error {
			return h.HandleMessageList(&responses.PaginatedMessagesResponse{Data: repeat(styleMessage(), count), Pagination: forward}, config)
		},
		"webhooks": func(h ResponseHandler) error {
			return h.HandleWebhookList(&responses.PaginatedWebhooksResponse{Data: repeat(styleWebhook(), count), Pagination: forward}, config)
		},
		"routes": func(h ResponseHandler) error {
			return h.HandleRouteList(&responses.PaginatedRoutesResponse{Data: repeat(styleRoute(), count), Pagination: forward}, config)
		},
		"suppressions": func(h ResponseHandler) error {
			return h.HandleSuppressionList(&responses.PaginatedSuppressionsResponse{Data: repeat(styleSuppression(), count), Pagination: forward}, config)
		},
		"SMTP credentials": func(h ResponseHandler) error {
			return h.HandleSMTPList(&responses.PaginatedSMTPCredentialsResponse{Data: repeat(styleSMTP(), count), Pagination: forward}, config)
		},
		"API keys": func(h ResponseHandler) error {
			return h.HandleAPIKeyList(&responses.PaginatedAPIKeysResponse{Data: repeat(styleAPIKey(), count), Pagination: forward}, config)
		},
		"sub-accounts": func(h ResponseHandler) error {
			return h.HandleSubAccountList(&responses.PaginatedSubAccountsResponse{Data: repeat(styleSubAccount(), count), Pagination: forward}, config)
		},
		"contacts": func(h ResponseHandler) error { return h.HandleContactList(contacts, config) },
		"lists":    func(h ResponseHandler) error { return h.HandleListsList(lists, config) },
		"members": func(h ResponseHandler) error {
			return h.HandleListMemberList(members, ListConfig{SuccessMessage: "Retrieved", EmptyMessage: "None found", ItemName: "members"})
		},
		"memberships": func(h ResponseHandler) error {
			return h.HandleContactMembershipList(memberships, ListConfig{SuccessMessage: "Retrieved", EmptyMessage: "None found", ItemName: "memberships"})
		},
		"segments":           func(h ResponseHandler) error { return h.HandleSegmentList(segments, config) },
		"segment members":    func(h ResponseHandler) error { return h.HandleSegmentMemberList(segmentMembers, config) },
		"templates":          func(h ResponseHandler) error { return h.HandleTemplateList(templates, config) },
		"campaigns":          func(h ResponseHandler) error { return h.HandleCampaignList(campaigns, config) },
		"recipients":         func(h ResponseHandler) error { return h.HandleCampaignRecipientList(recipients, config) },
		"campaign templates": func(h ResponseHandler) error { return h.HandleCampaignTemplateList(campaignTemplates, config) },
		"versions": func(h ResponseHandler) error {
			versions := templateVersionsFixture()
			versions.Data = repeat(versions.Data[0], count)
			return h.HandleTemplateVersionList(versions, config)
		},
	}
}

func repeat[T any](item T, count int) []T {
	items := make([]T, count)
	for i := range items {
		items[i] = item
	}
	return items
}

func TestEveryListEndsWithTheShowingLineAndThePageFlags(t *testing.T) {
	for _, format := range []string{"table", "plain"} {
		for _, count := range []int{1, 2} {
			for itemName, render := range everyList(count) {
				t.Run(format+"/"+itemName, func(t *testing.T) {
					output := renderWith(t, format, render)
					if count == 1 {
						itemName = strings.TrimSuffix(itemName, "s")
					}
					if itemName == "versions" || itemName == "version" {
						// The API returns every version of a template on one page.
						assert.True(t, strings.HasSuffix(output, "\nShowing "+formatInt(count)+" "+itemName+"\n"), output)
						return
					}
					assert.True(t, strings.HasSuffix(output, "\nShowing "+formatInt(count)+" "+itemName+
						" (more available)\n--after next-page\n--before previous-page\n"), output)
				})
			}
		}
	}
}

// listTableHeads names the first two columns of each list table: the name,
// or the most identifying field of a resource without one, then the ID.
var listTableHeads = map[string][]string{
	"domains":            {"DOMAIN", "ID"},
	"messages":           {"SUBJECT", "ID"},
	"webhooks":           {"NAME", "ID"},
	"routes":             {"NAME", "ID"},
	"suppressions":       {"EMAIL", "ID"},
	"SMTP credentials":   {"NAME", "ID"},
	"API keys":           {"LABEL", "ID"},
	"sub-accounts":       {"NAME", "ID"},
	"contacts":           {"EMAIL", "ID"},
	"lists":              {"NAME", "ID"},
	"members":            {"EMAIL", "CONTACT ID"},
	"memberships":        {"LIST", "LIST ID"},
	"segments":           {"NAME", "ID"},
	"segment members":    {"EMAIL", "CONTACT ID"},
	"templates":          {"NAME", "ID"},
	"campaigns":          {"NAME", "ID"},
	"recipients":         {"EMAIL", "CONTACT ID"},
	"campaign templates": {"NAME", "ID"},
	"versions":           {"VERSION", "ID"},
}

// listView is the fields of each item of a list view: every field, which
// plain and CSV output show, the summary columns of its table, and the label
// of each field.
type listView struct {
	fields, columns []string
	headers         map[string]string
}

// listViews holds every list view, keyed by the names of everyList.
var listViews = map[string]listView{
	"domains":              {domainListFields, domainTableColumns, domainHeaders},
	"messages":             {messageListFields, messageTableColumns, messageHeaders},
	"messages with detail": {detailedMessageListFields, detailedMessageTableColumns, messageHeaders},
	"webhooks":             {webhookListFields, webhookTableColumns, webhookHeaders},
	"routes":               {routeFields, routeTableColumns, routeHeaders},
	"suppressions":         {suppressionFields, suppressionTableColumns, suppressionHeaders},
	"SMTP credentials":     {smtpListFields, smtpTableColumns, smtpHeaders},
	"API keys":             {apiKeyListFields, apiKeyTableColumns, apiKeyHeaders},
	"sub-accounts":         {subAccountListFields, subAccountTableColumns, subAccountHeaders},
	"contacts":             {contactFields, contactTableColumns, contactHeaders},
	"lists":                {listFields, listTableColumns, listHeaders},
	"members":              {listMemberFields, listMemberTableColumns, listMemberHeaders},
	"memberships":          {contactMembershipFields, contactMembershipTableColumns, listMemberHeaders},
	"segments":             {segmentFields, segmentTableColumns, segmentHeaders},
	"segment members":      {segmentMemberFields, segmentMemberFields, segmentMemberHeaders},
	"templates":            {templateListFields, templateTableColumns, templateHeaders},
	"campaigns":            {campaignListFields, campaignTableColumns, campaignHeaders},
	"recipients":           {campaignRecipientFields, campaignRecipientTableColumns, campaignRecipientHeaders},
	"campaign templates":   {campaignTemplateListFields, campaignTemplateTableColumns, campaignTemplateHeaders},
	"versions":             {templateVersionFields, templateVersionTableColumns, templateVersionHeaders},
}

// TestListTableColumnsAreFieldsOfThePlainAndCSVList checks that the table of
// every list shows a summary of its fields: the name and the ID, then other
// fields in the order of plain and CSV output.
func TestListTableColumnsAreFieldsOfThePlainAndCSVList(t *testing.T) {
	for name := range everyList(1) {
		require.Contains(t, listViews, name)
	}
	for name, view := range listViews {
		t.Run(name, func(t *testing.T) {
			assert.Equal(t, view.fields[:2], view.columns[:2])
			remaining := view.fields
			for _, column := range view.columns {
				i := slices.Index(remaining, column)
				require.GreaterOrEqual(t, i, 0, "column %s is not a field after the previous column", column)
				remaining = remaining[i+1:]
			}
		})
	}
}

// TestListTablesShowTheirColumnsWithThePlainLabels checks that the table of
// every list shows its summary columns, each headed by the label plain
// output gives the field.
func TestListTablesShowTheirColumnsWithThePlainLabels(t *testing.T) {
	for name, render := range everyList(1) {
		t.Run(name, func(t *testing.T) {
			view := listViews[name]
			want := make([]string, len(view.columns))
			for i, column := range view.columns {
				require.NotEmpty(t, view.headers[column], column)
				want[i] = strings.ToUpper(view.headers[column])
			}
			assert.Equal(t, want, tableCells(renderWith(t, "table", render))[0])
		})
	}
}

func TestListTablesPutTheNameThenTheID(t *testing.T) {
	for name, render := range everyList(1) {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, listTableHeads, name)
			assert.Equal(t, listTableHeads[name], tableCells(renderWith(t, "table", render))[0][:2])
		})
	}
}

// listPlainHeads names the first two fields of each item of a plain list: the
// same name and ID as the table's first two columns.
var listPlainHeads = map[string][]string{
	"domains":            {"Domain", "ID"},
	"messages":           {"Subject", "ID"},
	"webhooks":           {"Name", "ID"},
	"routes":             {"Name", "ID"},
	"suppressions":       {"Email", "ID"},
	"SMTP credentials":   {"Name", "ID"},
	"API keys":           {"Label", "ID"},
	"sub-accounts":       {"Name", "ID"},
	"contacts":           {"Email", "ID"},
	"lists":              {"Name", "ID"},
	"members":            {"Email", "Contact ID"},
	"memberships":        {"List", "List ID"},
	"segments":           {"Name", "ID"},
	"segment members":    {"Email", "Contact ID"},
	"templates":          {"Name", "ID"},
	"campaigns":          {"Name", "ID"},
	"recipients":         {"Email", "Contact ID"},
	"campaign templates": {"Name", "ID"},
	"versions":           {"Version", "ID"},
}

// plainItems returns the label of each field line of each item of a plain
// list, which follows the success line and ends before the showing line.
func plainItems(output string) [][]string {
	blocks := strings.Split(strings.SplitN(output, "\n", 2)[1], "\n\n")
	var items [][]string
	for _, block := range blocks {
		if strings.HasPrefix(block, "Showing ") {
			break
		}
		var labels []string
		for _, line := range strings.Split(strings.TrimSpace(block), "\n") {
			labels = append(labels, strings.SplitN(line, ":", 2)[0])
		}
		items = append(items, labels)
	}
	return items
}

func TestPlainListsWriteEachItemAsFlatLinesWithTheNameThenTheID(t *testing.T) {
	for name, render := range everyList(2) {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, listPlainHeads, name)
			output := renderWith(t, "plain", render)
			items := plainItems(output)
			require.Len(t, items, 2, output)
			for _, labels := range items {
				assert.Equal(t, listPlainHeads[name], labels[:2])
			}
			assert.NotRegexp(t, `(?m)^ +[A-Z][A-Za-z ]*: `, output, "no indented field lines")
		})
	}
}

// listCSVHeads names the first two columns of each list's csv.
var listCSVHeads = map[string][]string{
	"domains":            {"domain", "id"},
	"messages":           {"subject", "id"},
	"webhooks":           {"name", "id"},
	"routes":             {"name", "id"},
	"suppressions":       {"email", "id"},
	"SMTP credentials":   {"name", "id"},
	"API keys":           {"label", "id"},
	"sub-accounts":       {"name", "id"},
	"contacts":           {"email", "id"},
	"lists":              {"name", "id"},
	"members":            {"email", "contact_id"},
	"memberships":        {"list_name", "list_id"},
	"segments":           {"name", "id"},
	"segment members":    {"email", "contact_id"},
	"templates":          {"name", "id"},
	"campaigns":          {"name", "id"},
	"recipients":         {"email", "contact_id"},
	"campaign templates": {"name", "id"},
	"versions":           {"version", "id"},
}

func TestCSVListsPutTheNameThenTheIDAndNoObjectColumn(t *testing.T) {
	for name, render := range everyList(1) {
		t.Run(name, func(t *testing.T) {
			require.Contains(t, listCSVHeads, name)
			headers, _ := readCSV(t, renderWith(t, "csv", render))
			assert.Equal(t, listCSVHeads[name], headers[:2])
			assert.NotContains(t, headers, "object")
		})
	}
}

func TestPlainSingleViewsDoNotStartWithTheID(t *testing.T) {
	for name, r := range renders() {
		if r.sparse {
			continue
		}
		t.Run(name, func(t *testing.T) {
			output := strings.TrimLeft(renderWith(t, "plain", r.render), "\n")
			assert.False(t, strings.HasPrefix(output, "ID:"), output)
		})
	}
}

// callLabels are the call counter labels of webhooks and routes.
var callLabels = []string{"Successful Calls", "Failed Calls", "Errors Since Last Success", "Last Called"}

func TestWebhooksAndRoutesShowTheirCallsWithTheSameLabelsInEveryView(t *testing.T) {
	route, webhook := styleRoute(), styleWebhook()
	views := map[string]func(ResponseHandler) error{
		"route list": func(h ResponseHandler) error {
			return h.HandleRouteList(&responses.PaginatedRoutesResponse{Data: []responses.Route{route}}, ListConfig{})
		},
		"route":         func(h ResponseHandler) error { return h.HandleSingleRoute(&route, SingleConfig{}) },
		"updated route": func(h ResponseHandler) error { return h.HandleUpdateRoute(&route, ResultConfig{}) },
		"webhook list": func(h ResponseHandler) error {
			return h.HandleWebhookList(&responses.PaginatedWebhooksResponse{Data: []responses.Webhook{webhook}}, ListConfig{})
		},
		"webhook":         func(h ResponseHandler) error { return h.HandleSingleWebhook(&webhook, SingleConfig{}) },
		"updated webhook": func(h ResponseHandler) error { return h.HandleUpdateWebhook(&webhook, ResultConfig{}) },
	}
	for name, render := range views {
		t.Run(name, func(t *testing.T) {
			plain := renderWith(t, "plain", render)
			for _, label := range callLabels {
				assert.Contains(t, plain, "\n"+label+": ")
			}
			assert.NotContains(t, plain, "Webhook ID")
			if strings.HasSuffix(name, "list") {
				return
			}
			table := renderWith(t, "table", render)
			for _, label := range callLabels {
				assert.Contains(t, table, "│ "+label+" ")
			}
		})
	}
}

func TestPlainSingleViewsStartTheFieldsRightAfterTheHeading(t *testing.T) {
	credential, key, subAccount, domain := styleSMTP(), styleAPIKey(), styleSubAccount(), styleDomain()
	views := map[string]func(ResponseHandler) error{
		"smtp": func(h ResponseHandler) error {
			return h.HandleSingleSMTP(&credential, SingleConfig{SuccessMessage: "Done"})
		},
		"created smtp": func(h ResponseHandler) error {
			return h.HandleCreateSMTP(&credential, ResultConfig{SuccessMessage: "Done"})
		},
		"api key":         func(h ResponseHandler) error { return h.HandleSingleAPIKey(&key, SingleConfig{SuccessMessage: "Done"}) },
		"created api key": func(h ResponseHandler) error { return h.HandleCreateAPIKey(&key, ResultConfig{SuccessMessage: "Done"}) },
		"updated api key": func(h ResponseHandler) error { return h.HandleUpdateAPIKey(&key, ResultConfig{SuccessMessage: "Done"}) },
		"sub-account": func(h ResponseHandler) error {
			return h.HandleSingleSubAccount(&subAccount, SingleConfig{SuccessMessage: "Done"})
		},
		"domain": func(h ResponseHandler) error {
			return h.HandleSingleDomain(&domain, SingleConfig{SuccessMessage: "Done"})
		},
	}
	for name, render := range views {
		t.Run(name, func(t *testing.T) {
			output := renderWith(t, "plain", render)
			assert.Regexp(t, `^Done\n(Name|Label|Domain): `, output)
		})
	}
}

// TestFormatWebhookEventsNamesEachEventAlone checks formatWebhookEvents over
// every event: a webhook with that event's on_<name> field alone set true
// shows that event's name alone.
func TestFormatWebhookEventsNamesEachEventAlone(t *testing.T) {
	for _, event := range webhooks.Events {
		var webhook responses.Webhook
		require.NoError(t, json.Unmarshal([]byte(`{"on_`+event.Name+`":true}`), &webhook))

		assert.Equal(t, event.Name, formatWebhookEvents(&webhook))
	}
}

// TestWebhookViewsShowTheSendingTypeChangedEvent checks that every view of a
// webhook with dns_error and sending_type_changed on shows the two events,
// in the order of webhooks.Events, in table, plain and CSV output.
func TestWebhookViewsShowTheSendingTypeChangedEvent(t *testing.T) {
	webhook := styleWebhook()
	webhook.OnDelivered, webhook.OnContactCreated = false, false
	webhook.OnDNSError, webhook.OnSendingTypeChanged = true, true
	views := map[string]func(h ResponseHandler) error{
		"webhook":         func(h ResponseHandler) error { return h.HandleSingleWebhook(&webhook, SingleConfig{}) },
		"created webhook": func(h ResponseHandler) error { return h.HandleCreateWebhook(&webhook, ResultConfig{}) },
		"updated webhook": func(h ResponseHandler) error { return h.HandleUpdateWebhook(&webhook, ResultConfig{}) },
		"webhook list": func(h ResponseHandler) error {
			return h.HandleWebhookList(&responses.PaginatedWebhooksResponse{Data: []responses.Webhook{webhook}}, ListConfig{})
		},
	}
	const events = "dns_error, sending_type_changed"
	for name, render := range views {
		t.Run(name, func(t *testing.T) {
			if name == "webhook list" {
				assert.Contains(t, renderWith(t, "table", render), events)
			} else {
				assert.Contains(t, tableCells(renderWith(t, "table", render)), []string{"Events", events})
			}
			assert.Contains(t, renderWith(t, "plain", render), "\nEvents: "+events+"\n")
			_, rows := readCSV(t, renderWith(t, "csv", render))
			assert.Equal(t, events, rows[0]["events"])
		})
	}
}

// TestWebhookOriginsShowAllWhenTheAPIReturnsNone checks the Origins field of
// each webhook view: a webhook whose origins are null, every origin, shows
// all in table and plain output and an empty cell in CSV, and one with two
// shows both. A table of webhooks has no Origins column.
func TestWebhookOriginsShowAllWhenTheAPIReturnsNone(t *testing.T) {
	tests := []struct {
		origins      []string
		display, csv string
	}{
		{nil, "all", ""},
		{[]string{"api", "system"}, "api, system", "api, system"},
	}
	for _, tt := range tests {
		webhook := styleWebhook()
		webhook.Origins = tt.origins
		views := map[string]func(h ResponseHandler) error{
			"webhook":         func(h ResponseHandler) error { return h.HandleSingleWebhook(&webhook, SingleConfig{}) },
			"created webhook": func(h ResponseHandler) error { return h.HandleCreateWebhook(&webhook, ResultConfig{}) },
			"updated webhook": func(h ResponseHandler) error { return h.HandleUpdateWebhook(&webhook, ResultConfig{}) },
			"webhook list": func(h ResponseHandler) error {
				return h.HandleWebhookList(&responses.PaginatedWebhooksResponse{Data: []responses.Webhook{webhook}}, ListConfig{})
			},
		}
		for name, render := range views {
			t.Run(tt.display+"/"+name, func(t *testing.T) {
				table := renderWith(t, "table", render)
				if name == "webhook list" {
					assert.NotContains(t, table, "ORIGINS")
				} else {
					assert.Contains(t, tableCells(table), []string{"Origins", tt.display})
				}
				assert.Contains(t, renderWith(t, "plain", render), "\nOrigins: "+tt.display+"\n")
				_, rows := readCSV(t, renderWith(t, "csv", render))
				assert.Equal(t, tt.csv, rows[0]["origins"])
			})
		}
	}
}

func TestWebhookListShowsEventsInEveryFormat(t *testing.T) {
	for _, format := range []string{"table", "plain", "csv"} {
		t.Run(format, func(t *testing.T) {
			var out bytes.Buffer
			h := testHandler(t, format, &out, io.Discard)
			webhook := styleWebhook()

			require.NoError(t, h.HandleWebhookList(&responses.PaginatedWebhooksResponse{Data: []responses.Webhook{webhook}}, ListConfig{}))
			assert.Contains(t, out.String(), formatWebhookEvents(&webhook))
		})
	}
}

// TestDeliveryTimeTableNamesThePerDomainColumnAndCountsDomains checks the
// hyphenated header and the singular and plural domain counts.
func TestDeliveryTimeTableNamesThePerDomainColumnAndCountsDomains(t *testing.T) {
	stats := styleDeliveryTimes()
	output := renderWith(t, "table", func(h ResponseHandler) error { return h.HandleDeliveryTimeStats(stats, StatsConfig{}) })
	assert.Contains(t, output, "PER-DOMAIN DELIVERY TIMES")
	assert.Equal(t, "1 domain", tableCells(output)[1][3])

	stats.Data[0].DeliveryTimes = append(stats.Data[0].DeliveryTimes, stats.Data[0].DeliveryTimes[0])
	output = renderWith(t, "table", func(h ResponseHandler) error { return h.HandleDeliveryTimeStats(stats, StatsConfig{}) })
	assert.Equal(t, "2 domains", tableCells(output)[1][3])
}

// TestBounceTableNamesItsColumnsLikePlainOutputAndCountsTypes checks the
// header that matches the plain label, the singular and plural type counts,
// and the blank line before each period's classifications.
func TestBounceTableNamesItsColumnsLikePlainOutputAndCountsTypes(t *testing.T) {
	period := time.Date(2026, 9, 10, 10, 0, 0, 0, time.UTC)
	stats := &responses.BounceStatisticsResponse{Data: []responses.BounceStatistics{{
		FromTimestamp: period, ToTimestamp: period.Add(time.Hour),
		Bounces: []responses.Bounce{{Classification: "BadMailbox", Count: 3}},
	}}}
	render := func(h ResponseHandler) error { return h.HandleBounceStats(stats, StatsConfig{}) }

	output := renderWith(t, "table", render)
	assert.Equal(t, "BOUNCE CLASSIFICATIONS", tableCells(output)[0][2])
	assert.Equal(t, "1 type", tableCells(output)[1][2])
	assert.Contains(t, output, "┘\n\nBounce Classifications - ")
	assert.Contains(t, renderWith(t, "plain", render), "  Bounce Classifications:\n")

	stats.Data[0].Bounces = append(stats.Data[0].Bounces, responses.Bounce{Classification: "Spam", Count: 1})
	assert.Equal(t, "2 types", tableCells(renderWith(t, "table", render))[1][2])
}

func TestMessageContentPreviewCutsWholeCharacters(t *testing.T) {
	message := styleMessage()
	content := strings.Repeat("é", 120)
	message.Content = &content
	render := func(h ResponseHandler) error { return h.HandleSingleMessage(&message, SingleConfig{}) }

	assert.Contains(t, tableCells(renderWith(t, "table", render)),
		[]string{"Content", strings.Repeat("é", 97) + "..."})
}
