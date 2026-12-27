//go:build cgo && rustduckdb && rustazuresql && !quickdev

package commands

import (
	"context"
	"slices"
	"sync"
	"time"

	"github.com/teranos/QNTX/ats/storage"
	"github.com/teranos/QNTX/ats/storage/azuresqlcgo"
	"github.com/teranos/QNTX/internal/entra"
	errors "github.com/teranos/sacred-error"
)

// databaseScope is what a token is for that logs in to Azure SQL.
const databaseScope = "https://database.windows.net/.default"

// tokenEndsWithin is how long before its end a token is no longer handed out:
// longer than a paused database is waited for.
const tokenEndsWithin = 5 * time.Minute

// "so these are QNTX namespaces"
//
// azureSQLRecord is a namespace's record in Azure SQL.
//
// A free database spends its month on being awake, and any login wakes it. So
// the record answers as one file (storage.FiledRecord): once the landing file
// holds all of it, opening the namespace does not read it again. This node is
// the only one that writes it.
type azureSQLRecord struct {
	*azuresqlcgo.AzureSQLStore
	at   string
	mu   sync.Mutex
	held bool
}

func (*azureSQLRecord) what() string { return "the azure sql store" }

// afterSend has nothing to do: a send is rows in a table.
func (*azureSQLRecord) afterSend(string) error { return nil }

// pauses says the record is asleep between sends (pausingRecord).
func (*azureSQLRecord) pauses() {}

func (r *azureSQLRecord) Files() ([]string, error) { return []string{r.at}, nil }

func (r *azureSQLRecord) HeldFiles() ([]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if !r.held {
		return nil, nil
	}
	return []string{r.at}, nil
}

func (r *azureSQLRecord) HoldFiles(files []string) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.held = r.held || slices.Contains(files, r.at)
	return nil
}

// openAzureSQLRecord is the record at the database a namespace names, logged in
// to as this node. It reaches nothing yet.
func openAzureSQLRecord(named string, node azureNode, namespace string) (record, error) {
	server, database, err := storage.AzureSQLAt(named)
	if err != nil {
		return nil, errors.Wrapf(err, "the azure sql record of %s names no database", namespace)
	}
	store, err := azuresqlcgo.NewAzureSQLStore("Server=tcp:"+server+",1433;Database="+database+";Encrypt=true", namespace, node.logsIn())
	if err != nil {
		return nil, errors.Wrapf(err, "the azure sql record of %s did not open", namespace)
	}
	return &azureSQLRecord{AzureSQLStore: store, at: named}, nil
}

// logsIn trades the node's identity token for one of the database's, and keeps
// it until it is about to end.
func (n azureNode) logsIn() azuresqlcgo.LogsIn {
	var mu sync.Mutex
	var kept entra.Token
	return func(ctx context.Context) (string, error) {
		mu.Lock()
		defer mu.Unlock()
		if time.Until(kept.Until) > tokenEndsWithin {
			return kept.Value, nil
		}
		if n.tenant == "" || n.client == "" {
			return "", errors.New("[usage.azure] names no tenant and client, so this node has no identity at Azure")
		}
		proves := n.proves()
		if proves == nil {
			return "", errors.New("this node has not been given its identity yet")
		}
		token, err := entra.Trade(ctx, entra.Login, n.tenant, n.client, databaseScope, proves)
		if err != nil {
			return "", err
		}
		kept = token
		return kept.Value, nil
	}
}
