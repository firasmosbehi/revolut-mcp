package service

type SpendGroupView struct {
	Key      string `json:"key"`
	Currency string `json:"currency"`
	Total    string `json:"total"`
	Count    int    `json:"count"`
}

type RecurringView struct {
	Key          string `json:"key"`
	Currency     string `json:"currency"`
	Cadence      string `json:"cadence"`
	Amount       string `json:"amount"`
	IntervalDays int    `json:"interval_days"`
	Count        int    `json:"count"`
	LastSeen     string `json:"last_seen"`
	NextExpected string `json:"next_expected"`
}

type AnomalyView struct {
	TransactionID string `json:"transaction_id"`
	AccountID     string `json:"account_id"`
	Rule          string `json:"rule"`
	Reason        string `json:"reason"`
	Amount        string `json:"amount"`
	Currency      string `json:"currency"`
	CreatedAt     string `json:"created_at"`
}

type AccountSync struct {
	AccountID     string `json:"account_id"`
	Fetched       int    `json:"fetched"`
	Inserted      int    `json:"inserted"`
	Updated       int    `json:"updated"`
	SyncedThrough string `json:"synced_through"`
}

type SyncResult struct {
	Accounts []AccountSync `json:"accounts"`
}

type ExportResult struct {
	Path string `json:"path"`
	Rows int    `json:"rows"`
}
