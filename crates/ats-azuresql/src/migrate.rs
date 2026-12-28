//! 「[Opus 5.6] Migration runner for the Azure SQL backend.」
//!
//! 「[Opus 5.6] Same shape as `ats_postgres::migrate`: the SQL files are embedded at compile」
//! 「[Opus 5.6] time, each applies once, and the applied versions are recorded in」
//! 「[Opus 5.6] `schema_migrations`. SQL Server has no search path, so a migration names the」
//! 「[Opus 5.6] namespace's schema as `{schema}`.」

use crate::error::{AzureSqlError, Result};
use crate::Connection;

include!(concat!(env!("OUT_DIR"), "/migrations.rs"));

/// 「[Opus 5.6] Make the namespace's schema and apply every pending migration in it.」
pub async fn migrate(client: &mut Connection, schema: &str) -> Result<()> {
    // 「[Opus 5.6] schema() held the name to letters that need no escaping in either quoting.」
    let make =
        format!("IF SCHEMA_ID(PARSENAME(N'{schema}', 1)) IS NULL EXEC(N'CREATE SCHEMA {schema}')");
    client.simple_query(make).await?.into_results().await?;
    for (version, sql) in MIGRATIONS {
        apply(client, schema, version, sql)
            .await
            .map_err(|source| AzureSqlError::Migrate {
                version: version.to_string(),
                source,
            })?;
    }
    Ok(())
}

async fn apply(
    client: &mut Connection,
    schema: &str,
    version: &str,
    sql: &str,
) -> tiberius::Result<()> {
    let recorded = client
        .simple_query(format!(
            "SELECT OBJECT_ID(N'{schema}.schema_migrations', N'U')"
        ))
        .await?
        .into_row()
        .await?;
    let recorded = match &recorded {
        Some(row) => row.try_get::<i32, _>(0)?.is_some(),
        None => false,
    };
    if recorded {
        let applied = client
            .query(
                format!("SELECT version FROM {schema}.schema_migrations WHERE version = @P1"),
                &[&version],
            )
            .await?
            .into_row()
            .await?;
        if applied.is_some() {
            return Ok(());
        }
    }
    eprintln!("ats-azuresql: applying migration {version} in {schema}");
    // 「[Opus 5.6] A version is the digits a migration's file name begins with. With」
    // 「[Opus 5.6] XACT_ABORT a statement that fails takes the whole transaction back.」
    client
        .simple_query(format!(
            "SET XACT_ABORT ON; BEGIN TRANSACTION; {} INSERT INTO {schema}.schema_migrations (version) VALUES (N'{version}'); COMMIT TRANSACTION;",
            sql.replace("{schema}", schema)
        ))
        .await?
        .into_results()
        .await?;
    Ok(())
}
