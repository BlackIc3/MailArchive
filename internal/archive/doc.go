// Package archive contains the jobs that talk to IMAP servers: discovery,
// archiving and verification of the local archive.
//
// Access to the server is strictly read-only: folders are opened with
// EXAMINE and messages fetched with BODY.PEEK[], so nothing (not even the
// \Seen flag) is ever changed on the server.
//
// Discovery lists all folders and fetches every message's UID and
// RFC822.SIZE, which gives exact totals before anything is downloaded. The
// work plan is "server UIDs minus already archived", so resuming and
// incremental archiving are the same code path.
//
// Archiving runs a pool of workers, each with its own IMAP connection,
// fetching batches of UIDs (cut by bytes and count) and preferring the
// folder they already have selected. The number of connections adapts to
// the provider (AIMD): it grows slowly while all is well and halves on
// throttling signals, with exponential backoff. Failing batches are split
// down to single messages before a message is recorded as failed. A watchdog
// drops connections that make no progress. One writer goroutine per account
// appends to the pack files, fsyncs and only then commits the catalog; an
// exclusive OS file lock keeps a second process from writing the same
// archive.
//
// Verification reads every stored message and checks it against the
// catalog's hash. Provable damage marks the content as damaged (rows are
// kept) so the next archive run downloads it again while the server still
// has it.
package archive
