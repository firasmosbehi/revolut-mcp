package mcpserver

import (
	"context"
	"encoding/json"
	"sort"
	"strings"
	"sync"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/shopspring/decimal"

	"github.com/firasmosbehi/revolut-mcp/internal/policy"
	"github.com/firasmosbehi/revolut-mcp/internal/revolut"
)

type fakeDrafts struct {
	mu      sync.Mutex
	creates []revolut.PaymentDraftRequest
}

func (f *fakeDrafts) CreatePaymentDraft(_ context.Context, r revolut.PaymentDraftRequest) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.creates = append(f.creates, r)
	return "rev-1", nil
}
func (f *fakeDrafts) DeletePaymentDraft(context.Context, string) error { return nil }
func (f *fakeDrafts) ListPaymentDrafts(context.Context) ([]revolut.PaymentDraftInfo, error) {
	return nil, nil
}
func (f *fakeDrafts) GetPaymentDraft(_ context.Context, id string) (revolut.PaymentDraftInfo, bool, error) {
	return revolut.PaymentDraftInfo{ID: id}, true, nil
}

func testPolicy() *policy.Policy {
	return &policy.Policy{
		AllowedCounterparties: map[string]policy.Counterparty{"cp1": {Label: "Acme", AccountID: "pinned-acc"}},
		AllowedSourceAccounts: []string{"acc1"},
		MaxPerPayment:         map[string]decimal.Decimal{"EUR": decimal.NewFromInt(500)},
		MaxPerDay:             map[string]decimal.Decimal{"EUR": decimal.NewFromInt(1000)},
		MaxOpenDrafts:         5, ReferenceMaxLen: 35,
	}
}

var draftNames = []string{"delete_payment_draft", "draft_payment", "list_payment_drafts"}

func listTools(t *testing.T, cs *mcp.ClientSession) []*mcp.Tool {
	t.Helper()
	res, err := cs.ListTools(context.Background(), nil)
	if err != nil {
		t.Fatal(err)
	}
	return res.Tools
}

func goodDraft() map[string]any {
	return map[string]any{"account_id": "acc1", "counterparty_id": "cp1", "amount": "10.50", "currency": "EUR", "reference": "Invoice 42"}
}

func TestDraftToolsAbsentUnlessEnabled(t *testing.T) {
	base := "detect_anomalies,export_csv,find_recurring,get_exchange_rate,get_transaction,list_accounts,list_counterparties,list_transactions,spending_summary,sync_transactions"
	names := func(cs *mcp.ClientSession) string {
		var n []string
		for _, tl := range listTools(t, cs) {
			n = append(n, tl.Name)
		}
		sort.Strings(n)
		return strings.Join(n, ",")
	}
	cs, _, _ := setupFull(t, &fakeAPI{}, nil)
	if got := names(cs); got != base {
		t.Fatalf("without drafts: %s", got)
	}
	cs, _, _ = setupFull(t, &fakeAPI{}, &fakeDrafts{})
	all := strings.Split(base+","+strings.Join(draftNames, ","), ",")
	sort.Strings(all)
	if got := names(cs); got != strings.Join(all, ",") {
		t.Fatalf("with drafts: %s", got)
	}
}

func TestNoToolCanSendPayment(t *testing.T) {
	cs, _, _ := setupFull(t, &fakeAPI{}, &fakeDrafts{})
	for _, tl := range listTools(t, cs) {
		isDraft := tl.Name == "draft_payment" || tl.Name == "list_payment_drafts" || tl.Name == "delete_payment_draft"
		for _, w := range []string{"pay", "transfer", "send", "confirm", "execute", "approve"} {
			if strings.Contains(tl.Name, w) && !isDraft {
				t.Errorf("tool %q contains %q", tl.Name, w)
			}
		}
		if isDraft && !strings.Contains(tl.Description, "never sends") {
			t.Errorf("%s description lacks 'never sends': %s", tl.Name, tl.Description)
		}
	}
}

func TestDraftToolAnnotations(t *testing.T) {
	cs, _, _ := setupFull(t, &fakeAPI{}, &fakeDrafts{})
	for _, tl := range listTools(t, cs) {
		a := tl.Annotations
		switch tl.Name {
		case "list_payment_drafts":
			if a == nil || !a.ReadOnlyHint {
				t.Errorf("%s: want ReadOnlyHint", tl.Name)
			}
		case "draft_payment":
			if a == nil || a.ReadOnlyHint || a.DestructiveHint == nil || *a.DestructiveHint {
				t.Errorf("%s: want ReadOnly=false, Destructive=false: %+v", tl.Name, a)
			}
		case "delete_payment_draft":
			if a == nil || a.ReadOnlyHint || (a.DestructiveHint != nil && !*a.DestructiveHint) {
				t.Errorf("%s: want ReadOnly=false, Destructive default true: %+v", tl.Name, a)
			}
		default:
			continue
		}
		if strings.Contains(tl.Description, "never changes anything in Revolut") {
			t.Errorf("%s: misleading description", tl.Name)
		}
	}
}

func TestDraftPaymentToolEndToEnd(t *testing.T) {
	dr := &fakeDrafts{}
	cs, auditPath, _ := setupFull(t, &fakeAPI{}, dr)
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "draft_payment", Arguments: goodDraft()})
	if err != nil || res.IsError {
		t.Fatalf("err=%v res=%+v", err, res)
	}
	b, _ := json.Marshal(res.StructuredContent)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	if m["draft_id"] != "rev-1" || m["status"] != "created" {
		t.Fatalf("out = %s", b)
	}
	if len(dr.creates) != 1 {
		t.Fatalf("creates = %d", len(dr.creates))
	}
	if n := len(auditLines(t, auditPath)); n != 1 {
		t.Fatalf("audit lines = %d", n)
	}
}

func TestDraftPaymentRejectedByPolicyIsToolError(t *testing.T) {
	dr := &fakeDrafts{}
	cs, _, _ := setupFull(t, &fakeAPI{}, dr)
	a := goodDraft()
	a["counterparty_id"] = "evil"
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "draft_payment", Arguments: a})
	if err != nil || !res.IsError {
		t.Fatalf("want tool error, err=%v res=%+v", err, res)
	}
	if txt := firstText(res); !strings.Contains(strings.ToLower(txt), "allow") {
		t.Errorf("text does not name the rule: %s", txt)
	}
	if len(dr.creates) != 0 {
		t.Fatal("API called")
	}
}

func TestUnknownFieldRejectedOnDraftTools(t *testing.T) {
	cs, _, _ := setupFull(t, &fakeAPI{}, &fakeDrafts{})
	bad := goodDraft()
	bad["receiver_account_id"] = "x"
	for name, args := range map[string]map[string]any{
		"draft_payment": bad, "list_payment_drafts": {"foo": 1}, "delete_payment_draft": {"draft_id": "a", "foo": 1},
	} {
		res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: name, Arguments: args})
		if err == nil && (res == nil || !res.IsError) {
			t.Errorf("%s: unknown field accepted", name)
		}
	}
}

func TestDraftCallsAreAudited(t *testing.T) {
	cs, auditPath, _ := setupFull(t, &fakeAPI{}, &fakeDrafts{})
	ctx := context.Background()
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "draft_payment", Arguments: goodDraft()})
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "list_payment_drafts", Arguments: map[string]any{}})
	_, _ = cs.CallTool(ctx, &mcp.CallToolParams{Name: "delete_payment_draft", Arguments: map[string]any{"draft_id": "rev-1"}})
	lines := auditLines(t, auditPath)
	if len(lines) != 3 {
		t.Fatalf("lines = %v", lines)
	}
	for i, n := range []string{"draft_payment", "list_payment_drafts", "delete_payment_draft"} {
		if !strings.Contains(lines[i], n) {
			t.Errorf("line %d: %s", i, lines[i])
		}
	}
}

func TestAuditRecordsDraftIDs(t *testing.T) {
	cs, auditPath, _ := setupFull(t, &fakeAPI{}, &fakeDrafts{})
	res, err := cs.CallTool(context.Background(), &mcp.CallToolParams{Name: "draft_payment", Arguments: goodDraft()})
	if err != nil || res.IsError {
		t.Fatal(err, res)
	}
	var e struct {
		Result map[string]string `json:"result"`
	}
	line := auditLines(t, auditPath)[0]
	if err := json.Unmarshal([]byte(line), &e); err != nil {
		t.Fatal(err)
	}
	if len(e.Result) != 2 || e.Result["draft_id"] != "rev-1" || len(e.Result["ledger_id"]) != 16 {
		t.Fatalf("result = %v in %s", e.Result, line)
	}
}
