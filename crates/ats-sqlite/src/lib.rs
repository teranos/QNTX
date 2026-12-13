#![cfg_attr(
    test,
    allow(
        clippy::unwrap_used,
        clippy::expect_used,
        clippy::panic,
        clippy::indexing_slicing,
        clippy::string_slice
    )
)]
//! SQLite storage backend for QNTX attestations
//!
//! This crate provides a persistent SQLite implementation of the ats storage traits,
//! enabling native platforms (server, Tauri desktop) to store attestations on disk.
//!
//! # Features
//!
//! - Implements `AttestationStore` and `QueryStore` traits
//! - Uses the same SQLite schema as the Go implementation for compatibility
//! - Supports in-memory databases for testing
//! - Thread-safe with proper connection handling
//!
//! # Example: Basic Usage
//!
//! ```rust,no_run
//! use ats_sqlite::SqliteStore;
//! use ats::{AttestationBuilder, storage::{AttestationStore, QueryStore}, AxFilter, EVERY_ROW};
//!
//! # fn main() -> Result<(), Box<dyn std::error::Error>> {
//! // Create an in-memory store
//! let mut store = SqliteStore::in_memory()?;
//!
//! // Create an attestation
//! let attestation = AttestationBuilder::new()
//!     .id("AS-test-1")
//!     .subject("ALICE")
//!     .predicate("knows")
//!     .context("work")
//!     .build();
//!
//! // Store it
//! store.put(attestation)?;
//!
//! // Retrieve it
//! let retrieved = store.get("AS-test-1")?;
//! assert!(retrieved.is_some());
//!
//! // Query with filters
//! let filter = AxFilter {
//!     subjects: vec!["ALICE".to_string()],
//!     limit: EVERY_ROW,
//!     ..Default::default()
//! };
//! let results = store.query(&filter)?;
//! # Ok(())
//! # }
//! ```
//!

pub mod alias;
pub mod error;
pub mod flight_recorder;
pub mod json;
pub mod migrate;
pub mod sql_stream;
pub mod store;

// Re-export proto conversion utilities from qntx-proto
pub use qntx_proto::proto_convert;

// FFI module for CGO integration
#[cfg(feature = "ffi")]
pub mod ffi;

// Generic SQL execution FFI for Go's database/sql/driver
#[cfg(feature = "ffi")]
pub mod sql_ffi;

// Re-export main types
pub use error::{Result, SqliteError};
pub use store::SqliteStore;
