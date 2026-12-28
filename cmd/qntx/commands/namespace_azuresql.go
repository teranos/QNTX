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

// 「[Opus 5.6] databaseScope is what a token is for that logs in to Azure SQL.」
const databaseScope = "https://database.windows.net/.default"

// 「[Opus 5.6] tokenEndsWithin is how long before its end a token is no longer handed out:」
// 「[Opus 5.6] longer than a paused database is waited for.」
const tokenEndsWithin = 5 * time.Minute

// "so these are QNTX namespaces"
//
// 「[Opus 5.6] azureSQLRecord is a namespace's record in Azure SQL.」
//
// 「[Opus 5.6] A free database spends its month on being awake, and any login wakes it. So」
// 「[Opus 5.6] the record answers as one file (storage.FiledRecord): once the landing file」
// 「[Opus 5.6] holds all of it, opening the namespace does not read it again. This node is」
// 「[Opus 5.6] the only one that writes it.」
type azureSQLRecord struct {
	*azuresqlcgo.AzureSQLStore
	at   string
	mu   sync.Mutex
	held bool
}

func (*azureSQLRecord) what() string { return "the azure sql store" }

// 「[Opus 5.6] afterSend has nothing to do: a send is rows in a table.」
func (*azureSQLRecord) afterSend(string) error { return nil }

// 「[Opus 5.6] pauses says the record is asleep between sends (pausingRecord).」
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

// 「[Opus 5.6] openAzureSQLRecord is the record at the database a namespace names, logged in」
// 「[Opus 5.6] to as this node. It reaches nothing yet.」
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

// 「[Opus 5.6] logsIn trades the node's identity token for one of the database's, and keeps」
// 「[Opus 5.6] it until it is about to end.」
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
