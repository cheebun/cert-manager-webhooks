// SPDX-License-Identifier: MIT

// Package webhook implements the cert-manager DNS-01 webhook TXT contract shared by
// every provider in this repository.
//
// For a given (zone, name):
//
//   - Present only adds: it creates a TXT record with the challenge value unless one with
//     an equal value already exists, and never updates or deletes any record.
//   - CleanUp deletes only the records whose value equals the challenge value, and nothing
//     else. If none match, it succeeds.
//   - Values are compared after NormalizeTXTValue on both sides.
//   - Both operations are idempotent and safe to call repeatedly.
//
// A provider implements three primitive calls (list, create, delete) and this package
// enforces the contract on top of them.
package webhook
