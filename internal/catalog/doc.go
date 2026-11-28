// Package catalog manages catalog.sqlite, the per-account database that maps
// IMAP folders and messages to blobs in the pack files and tracks sync state.
//
// Main tables:
//
//	folders      IMAP folders with UIDVALIDITY, counts and sizes from the last scan
//	blobs        one row per distinct message content (SHA-256 → pack location);
//	             "damaged" is set by verification or missing packs, rows are never deleted
//	messages     one row per (folder, UIDVALIDITY, UID) pointing to a blob
//	server_uids  the server's UIDs from the last successful scan
//	plan         failure records of messages that couldn't be archived
//	             ("lost" once they are gone from the server)
//	jobs, meta   job history, schema version and account id
//
// Identical messages (e.g. the same mail in two folders) are stored once.
// "Not yet archived" and folder completeness are computed from server_uids,
// never from counts, which would mislead once mail is deleted on the server.
//
// SQLite runs in WAL mode with synchronous=FULL (fullfsync on macOS) and a
// single writer per account. Databases are opened by plain file path through
// a dedicated driver instance: file: URIs are avoided because '#', '?' or '%'
// in a path would change which file is opened, and after opening the app
// checks that SQLite really opened that file.
package catalog
