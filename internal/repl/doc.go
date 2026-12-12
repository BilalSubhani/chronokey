// Package repl speaks the Redis/Valkey replication protocol in both directions.
//
// Replica side: connects to the primary with AUTH, REPLCONF and PSYNC, receives
// the RDB snapshot and then the stream of write commands, and sends
// REPLCONF ACK <offset> every second.
//
// Primary side: answers the shadow Valkey's PSYNC and forwards the exact bytes
// it received, so real Valkey computes every value.
package repl
