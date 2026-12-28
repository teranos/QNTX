//go:build cgo && rustduckdb && !rustazuresql && !quickdev

package commands

import errors "github.com/teranos/sacred-error"

// 「[Opus 5.6] openAzureSQLRecord stub: this binary was built without -tags rustazuresql,」
// 「[Opus 5.6] so ats-azuresql is not linked in and an azure sql namespace cannot open here.」
func openAzureSQLRecord(_ string, _ azureNode, namespace string) (record, error) {
	return nil, errors.Newf("%s keeps its record in azure sql, and this binary was built without -tags rustazuresql", namespace)
}
