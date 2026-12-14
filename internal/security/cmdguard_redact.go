package security

import "regexp"

var (
	redactFlagValue = regexp.MustCompile(`(?i)(--?(?:password|passwd|pass|pwd|secret|token|api[-_]?key|auth)[=\s]+)('[^']*'|"[^"]*"|\S+)`)
	redactEnvValue  = regexp.MustCompile(`(?i)\b([A-Z0-9_]*(?:PASSWORD|PASSWD|PWD|SECRET|TOKEN|API_?KEY|CREDENTIAL|AUTH)[A-Z0-9_]*=)('[^']*'|"[^"]*"|\S+)`)
	redactUserPass  = regexp.MustCompile(`(?i)(\s(?:-u|--user|--proxy-user)[=\s]+)('[^':]*:[^']*'|"[^":]*:[^"]*"|[^\s:'"]+:\S+)`)
	redactURLPass   = regexp.MustCompile(`(://[^/\s:@]+:)[^@\s/]+@`)
	redactAttachedP = regexp.MustCompile(`(\s-p)('[^']+'|"[^"]+"|[^\s'"-]\S*)`)
	dbClientMention = regexp.MustCompile(`\b(?:mysql|mariadb|mysqladmin|mysqldump|mycli|psql|pg_dump|pg_restore|mongo|mongosh|mongodump|redis-cli)\b`)
)

// RedactCommand scrubs credentials from a command line before it is stored or
// shown: everything Redact catches, plus the shapes a shell command carries
// that a general redactor cannot know are secrets (`-pPASSWORD` after a
// database client, `--password X`, `curl -u user:pass`, `NAME_PASSWORD=x`,
// `scheme://user:pass@host`).
func RedactCommand(s string) string {
	s = Redact(s)
	s = redactFlagValue.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactEnvValue.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactUserPass.ReplaceAllString(s, "${1}[REDACTED]")
	s = redactURLPass.ReplaceAllString(s, "${1}[REDACTED]@")
	if dbClientMention.MatchString(s) {
		s = redactAttachedP.ReplaceAllString(s, "${1}[REDACTED]")
	}
	return s
}
