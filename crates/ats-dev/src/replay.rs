//! "record a node's real statement stream (the trace I added today, made
//! permanent and switched on by an environment variable) and replay it on T.
//! That replaces guessing at production query shapes, which is today's open
//! risk on #2042."
//!
//! 「[Opus 5.5] ```text」
//! 「[Opus 5.5] ats-dev --db FILE bench replay STREAM [--runs N] [--drop-index NAME]...」
//! ```
//!
//! 「[Opus 5.5] STREAM is what `QNTX_SQL_STREAM` recorded (ats-sqlite's sql_stream).」
//! 「[Opus 5.5] bench/README.md says what each column is.」

use std::collections::HashMap;
use std::time::Instant;

use rusqlite::Connection;
use sacred_error::Error;

use crate::{fail, open_sqlite, Opts};

/// 「[Opus 5.5] One statement shape: every recorded call of one `sql` text.」
struct Shape {
    sql: String,
    count: u64,
    recorded_ns: Vec<u64>,
    conns: Vec<String>,
    /// 「[Opus 5.5] The first `--runs` `bound` texts, the statements as they ran.」
    bound: Vec<String>,
}

/// 「[Opus 5.5] A shape's plan on the store, or why it has none.」
#[derive(PartialEq)]
enum Plan {
    Lines(Vec<String>),
    /// 「[Opus 5.5] A statement EXPLAIN QUERY PLAN has nothing to say about.」
    NotPlanned,
    Fails(String),
}

/// 「[Opus 5.5] What running a shape's recorded statements cost on the store.」
struct Timed {
    us: Vec<f64>,
    errors: u64,
    first_error: Option<String>,
}

fn quantile(v: &mut [f64], p: f64) -> f64 {
    v.sort_by(|a, b| a.partial_cmp(b).unwrap_or(std::cmp::Ordering::Equal));
    let at = ((v.len().saturating_sub(1)) as f64 * p) as usize;
    v.get(at).copied().unwrap_or(0.0)
}

fn one_line(sql: &str) -> String {
    sql.split_whitespace().collect::<Vec<_>>().join(" ")
}

fn first_word(sql: &str) -> String {
    sql.split_whitespace()
        .next()
        .unwrap_or("")
        .trim_start_matches('(')
        .to_ascii_uppercase()
}

/// 「[Opus 5.5] The statements that read or change rows. The rest (pragmas, transactions,」
/// 「[Opus 5.5] schema) have no plan and are not run: a replay leaves the store as it found it.」
fn plannable(sql: &str) -> bool {
    matches!(
        first_word(sql).as_str(),
        "SELECT" | "WITH" | "INSERT" | "UPDATE" | "DELETE" | "REPLACE" | "VALUES"
    )
}

fn plan(conn: &Connection, sql: &str) -> Plan {
    if !plannable(sql) {
        return Plan::NotPlanned;
    }
    let mut stmt = match conn.prepare(&format!("EXPLAIN QUERY PLAN {sql}")) {
        Ok(s) => s,
        Err(e) => return Plan::Fails(e.to_string()),
    };
    // 「[Opus 5.5] Each `?` unbound, as NULL: the plan is chosen before any value is known.」
    let nulls = vec![rusqlite::types::Null; stmt.parameter_count()];
    let rows = stmt.query_map(rusqlite::params_from_iter(nulls), |r| {
        Ok((
            r.get::<_, i64>(0)?,
            r.get::<_, i64>(1)?,
            r.get::<_, String>(3)?,
        ))
    });
    let rows = match rows {
        Ok(r) => r,
        Err(e) => return Plan::Fails(e.to_string()),
    };
    // 「[Opus 5.5] id → depth, from each row's parent, so the tree prints as SQLite shows it.」
    let mut depth: HashMap<i64, usize> = HashMap::new();
    let mut lines = Vec::new();
    for row in rows {
        match row {
            Ok((id, parent, detail)) => {
                let d = depth.get(&parent).map_or(0, |d| d + 1);
                depth.insert(id, d);
                lines.push(format!("{}{detail}", "  ".repeat(d)));
            }
            Err(e) => return Plan::Fails(e.to_string()),
        }
    }
    Plan::Lines(lines)
}

/// 「[Opus 5.5] A full scan of a table (no index), and a temporary b-tree: what a plan」
/// 「[Opus 5.5] is flagged for.」
fn flags(p: &Plan) -> Vec<String> {
    let Plan::Lines(lines) = p else {
        return Vec::new();
    };
    let mut out: Vec<String> = lines
        .iter()
        .map(|l| l.trim())
        .filter(|l| {
            (l.starts_with("SCAN ")
                && !l.contains(" USING ")
                && !l.contains("CONSTANT ROW")
                && !l.contains("VIRTUAL TABLE"))
                || l.contains("TEMP B-TREE")
        })
        .map(str::to_string)
        .collect();
    out.sort();
    out.dedup();
    out
}

/// 「[Opus 5.5] Each recorded statement, as it ran, in a savepoint rolled back after it.」
fn time(conn: &Connection, shape: &Shape) -> Timed {
    let mut t = Timed {
        us: Vec::new(),
        errors: 0,
        first_error: None,
    };
    if !plannable(&shape.sql) {
        return t;
    }
    for bound in &shape.bound {
        let r = (|| -> rusqlite::Result<f64> {
            conn.execute_batch("SAVEPOINT replay")?;
            let start = Instant::now();
            let ran = (|| {
                let mut stmt = conn.prepare(bound)?;
                let mut rows = stmt.raw_query();
                while rows.next()?.is_some() {}
                Ok::<(), rusqlite::Error>(())
            })();
            let us = start.elapsed().as_secs_f64() * 1e6;
            conn.execute_batch("ROLLBACK TO replay; RELEASE replay")?;
            ran.map(|()| us)
        })();
        match r {
            Ok(us) => t.us.push(us),
            Err(e) => {
                t.errors += 1;
                t.first_error.get_or_insert_with(|| e.to_string());
            }
        }
    }
    t
}

fn read_stream(path: &str, runs: usize) -> Result<Vec<Shape>, Box<Error>> {
    use std::io::BufRead;
    let f = std::fs::File::open(path)
        .map_err(|e| fail("could not open the stream", format!("{path}: {e}")))?;
    let mut by_sql: HashMap<String, Shape> = HashMap::new();
    for (n, line) in std::io::BufReader::new(f).lines().enumerate() {
        let line = line.map_err(|e| fail("could not read the stream", format!("{path}: {e}")))?;
        if line.trim().is_empty() {
            continue;
        }
        let v: serde_json::Value = serde_json::from_str(&line).map_err(|e| {
            fail(
                "a stream line is not JSON",
                format!("{path}:{}: {e}", n + 1),
            )
        })?;
        let sql = v
            .get("sql")
            .and_then(serde_json::Value::as_str)
            .ok_or_else(|| fail("a stream line has no sql", format!("{path}:{}", n + 1)))?;
        let s = by_sql.entry(sql.to_string()).or_insert_with(|| Shape {
            sql: sql.to_string(),
            count: 0,
            recorded_ns: Vec::new(),
            conns: Vec::new(),
            bound: Vec::new(),
        });
        s.count += 1;
        if let Some(ns) = v.get("ns").and_then(serde_json::Value::as_u64) {
            s.recorded_ns.push(ns);
        }
        if let Some(c) = v.get("conn").and_then(serde_json::Value::as_str) {
            if !s.conns.iter().any(|x| x == c) {
                s.conns.push(c.to_string());
            }
        }
        if s.bound.len() < runs {
            if let Some(b) = v.get("bound").and_then(serde_json::Value::as_str) {
                s.bound.push(b.to_string());
            }
        }
    }
    let mut shapes: Vec<Shape> = by_sql.into_values().collect();
    shapes.sort_by(|a, b| b.count.cmp(&a.count).then_with(|| a.sql.cmp(&b.sql)));
    Ok(shapes)
}

fn us_quantiles(t: &Timed) -> (String, String) {
    if t.us.is_empty() {
        return ("-".into(), "-".into());
    }
    let mut v = t.us.clone();
    (
        format!("{:.0}", quantile(&mut v, 0.5)),
        format!("{:.0}", quantile(&mut v, 0.99)),
    )
}

fn print_plan(label: &str, p: &Plan) {
    match p {
        Plan::Lines(lines) => {
            for l in lines {
                println!("  {label}{l}");
            }
        }
        Plan::NotPlanned => println!("  {label}(not planned)"),
        Plan::Fails(e) => println!("  {label}FAILS: {e}"),
    }
}

pub fn run(o: &Opts, rest: &[&&String]) -> Result<(), Box<Error>> {
    let usage = "bench replay STREAM [--runs N] [--drop-index NAME]...";
    let mut it = rest.iter();
    let path = it
        .next()
        .ok_or_else(|| fail("bench replay needs the stream file", usage))?;
    let (mut runs, mut drop) = (20usize, Vec::new());
    while let Some(f) = it.next() {
        match f.as_str() {
            "--runs" => {
                let v = it
                    .next()
                    .ok_or_else(|| fail("--runs needs a number", usage))?;
                runs = v
                    .parse()
                    .map_err(|e| fail("--runs is not a number", format!("{v}: {e}")))?;
            }
            "--drop-index" => drop.push(
                it.next()
                    .ok_or_else(|| fail("--drop-index needs an index name", usage))?
                    .to_string(),
            ),
            other => {
                return Err(fail(
                    "unknown bench replay flag",
                    format!("{other}: {usage}"),
                ))
            }
        }
    }
    let shapes = read_stream(path, runs)?;
    let s = open_sqlite(o)?;
    let conn = s.connection();
    let calls: u64 = shapes.iter().map(|x| x.count).sum();

    // 「[Opus 5.5] Everything below happens in one transaction, rolled back at the end:」
    // 「[Opus 5.5] the dropped indexes and every replayed write come back.」
    conn.execute_batch("BEGIN")
        .map_err(|e| fail("BEGIN failed", e))?;
    let with: Vec<(Plan, Timed)> = shapes
        .iter()
        .map(|sh| (plan(conn, &sh.sql), time(conn, sh)))
        .collect();
    let without: Option<Vec<(Plan, Timed)>> = if drop.is_empty() {
        None
    } else {
        for name in &drop {
            conn.execute_batch(&format!("DROP INDEX \"{}\"", name.replace('"', "\"\"")))
                .map_err(|e| fail("could not drop the index", format!("{name}: {e}")))?;
        }
        Some(
            shapes
                .iter()
                .map(|sh| (plan(conn, &sh.sql), time(conn, sh)))
                .collect(),
        )
    };
    conn.execute_batch("ROLLBACK")
        .map_err(|e| fail("ROLLBACK failed", e))?;

    println!(
        "# stream={path} calls={calls} shapes={} db={} runs_per_shape<={runs}{}",
        shapes.len(),
        o.db,
        if drop.is_empty() {
            String::new()
        } else {
            format!(" dropped={}", drop.join(","))
        }
    );
    println!("# shape,count,conns,recorded_p50_us,recorded_p99_us,replayed,replay_p50_us,replay_p99_us,errors,flags | sql | plan");
    let (mut changed, mut worse, mut broken) = (0, 0, 0);
    for (i, sh) in shapes.iter().enumerate() {
        let Some((p, t)) = with.get(i) else { continue };
        let mut rec: Vec<f64> = sh.recorded_ns.iter().map(|n| *n as f64 / 1e3).collect();
        let (r50, r99) = (quantile(&mut rec, 0.5), quantile(&mut rec, 0.99));
        let (p50, p99) = us_quantiles(t);
        let fl = flags(p);
        println!(
            "{i},{},{},{r50:.0},{r99:.0},{},{p50},{p99},{},{}",
            sh.count,
            sh.conns.join("+"),
            t.us.len(),
            t.errors,
            if fl.is_empty() {
                "-".to_string()
            } else {
                fl.join(" + ")
            },
        );
        println!("  sql: {}", one_line(&sh.sql));
        print_plan("", p);
        if let Some(e) = &t.first_error {
            println!("  replay error: {e}");
        }
        let Some((p2, t2)) = without.as_ref().and_then(|w| w.get(i)) else {
            continue;
        };
        if p2 == p {
            continue;
        }
        changed += 1;
        let new: Vec<String> = flags(p2).into_iter().filter(|f| !fl.contains(f)).collect();
        let verdict = if matches!(p2, Plan::Fails(_)) && !matches!(p, Plan::Fails(_)) {
            broken += 1;
            "BREAKS".to_string()
        } else if !new.is_empty() {
            worse += 1;
            format!("WORSE: {}", new.join(" + "))
        } else {
            "changed, no new scan or temp b-tree".to_string()
        };
        let (q50, q99) = us_quantiles(t2);
        println!(
            "  without {}: {verdict}; replay_p50_us={q50} replay_p99_us={q99} errors={}",
            drop.join(","),
            t2.errors
        );
        print_plan("without: ", p2);
    }
    if !drop.is_empty() {
        println!(
            "# without {}: shapes={} plans_changed={changed} worse={worse} breaks={broken}",
            drop.join(","),
            shapes.len()
        );
    }
    Ok(())
}
