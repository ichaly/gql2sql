// Package journal builds the row trigger syntax shared by MySQL and SQLite.
package journal

// Rows emits separate triggers because the two databases accept one event per trigger.
func Rows(quote func(string) string, table, clock, tenant, prefix, upsert string) []string {
	var ddl []string
	for _, event := range []string{"INSERT", "UPDATE", "DELETE"} {
		body := "UPDATE " + quote(clock) + " SET version=version+1 WHERE slot='';"
		if tenant != "" {
			bump := func(row string) string {
				return "INSERT INTO " + quote(clock) + "(slot,version) VALUES (" + row + "." + quote(tenant) + ",1) " + upsert + ";"
			}
			body = ""
			if event != "INSERT" {
				body += bump("OLD")
			}
			if event != "DELETE" {
				body += bump("NEW")
			}
		}
		ddl = append(ddl, "CREATE TRIGGER "+quote(prefix+"_"+event)+" AFTER "+event+" ON "+quote(table)+" FOR EACH ROW BEGIN "+body+" END")
	}
	return ddl
}
