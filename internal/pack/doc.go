// Package pack implements the append-only pack files that hold the archived
// messages. Packs avoid millions of tiny files (slow on NTFS, painful for
// backups) and roll over at 1 GiB, which stays safe on FAT32/exFAT drives.
//
// # Format (version 1)
//
//	File header (16 bytes)
//	  magic    "MAPK"
//	  version  uint16 = 1
//	  flags    uint16 = 0
//	  reserved 8 bytes
//
//	Record (repeated)
//	  magic    "MREC"
//	  metaLen  uint32   length of the meta JSON
//	  dataLen  uint32   length of the compressed data
//	  rawLen   uint64   length of the original message
//	  sha256   32 bytes hash of the ORIGINAL raw message
//	  crc32c   uint32   checksum over meta + data
//	  meta     JSON     folder, uid, uidValidity, internalDate, flags
//	  data     one independent zstd frame with the raw RFC 822 message
//
// One zstd frame per message means any message can be read back with one
// seek and one decompression.
//
// # Safety rules
//
//   - Records are fsynced before the catalog commits them; a new pack's file
//     and directory entry are fsynced before anything is written into it.
//     After any I/O error the writer refuses further writes.
//   - Recovery never discards data: records the catalog doesn't know yet are
//     verified (CRC, decompression, content hash) and re-registered from
//     their meta; a damaged record resynchronises on the next valid one;
//     only bytes after the last valid record are cut off, after saving them
//     as <pack>.tail-<time>.
//   - The catalog's SHA-256 is the authority on reads (ReadMessage): the
//     decompressed bytes must hash to it, so a damaged header can't hide
//     intact content and a wrong location can't return another message.
//   - Only truncation, checksum or hash mismatches count as damage; other
//     I/O errors are reported as such (a flaky drive is not a broken
//     archive).
package pack
