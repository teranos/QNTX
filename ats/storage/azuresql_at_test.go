package storage

import "testing"

func TestAnAzureSQLRecordNamesAServerAndADatabase(t *testing.T) {
	server, database, err := AzureSQLAt("qntx-ns.database.windows.net/azns1")
	if err != nil || server != "qntx-ns.database.windows.net" || database != "azns1" {
		t.Errorf("AzureSQLAt = %q, %q, %v", server, database, err)
	}
	for _, named := range []string{
		"", "azns1", "qntx.database.windows.net", "qntx.database.windows.net/", ".database.windows.net/azns1",
		"example.com/azns1", "qntx.database.windows.net.example.com/azns1",
		"qntx.database.windows.net/azns1;User Id=sa", "a.b.database.windows.net/azns1", "qntx.database.windows.net/a/b",
	} {
		if _, _, err := AzureSQLAt(named); err == nil {
			t.Errorf("%q was taken", named)
		}
	}
}
