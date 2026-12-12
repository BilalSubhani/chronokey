// Package parse turns replicated write commands into change records.
//
// It extracts keys using the server's own key specs (COMMAND INFO), tracks
// SELECT, and groups MULTI/EXEC blocks into one transaction.
package parse
