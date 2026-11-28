package store

import "context"

// HasObjectives reports whether the project has any objective, in any
// initiative, with one existence query. The experimental-feature detection
// asks it instead of listing every initiative's objectives.
func (db *DB) HasObjectives(ctx context.Context) (bool, error) {
	var n int
	err := db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM objectives)`).Scan(&n)
	return n == 1, err
}

// HasRemoteRuns reports whether any remote (OpenHands) run was ever recorded,
// terminal or not.
func (db *DB) HasRemoteRuns(ctx context.Context) (bool, error) {
	var n int
	err := db.SQL().QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM remote_runs)`).Scan(&n)
	return n == 1, err
}
