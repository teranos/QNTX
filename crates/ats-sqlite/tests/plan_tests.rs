#![allow(clippy::unwrap_used, clippy::expect_used, clippy::panic)]
//! "ax composes in Rust. Then every query shape can be planned from the code, without tracing."
//!
//! 「[Opus 5.5] build_query_sql is the one composer of an ax read on sqlite. A name is」
//! 「[Opus 5.5] absent, one value, or more: two values already write the IN list and the」
//! 「[Opus 5.5] UNION ALL that every larger count repeats. So every SQL text it can write」
//! 「[Opus 5.5] is one of the shapes below, and each is planned against the schema the」
//! 「[Opus 5.5] migrations create. `cargo test -p ats-sqlite --test plan_tests -- --nocapture`」
//! 「[Opus 5.5] prints every plan.」

use std::collections::BTreeMap;

use ats::AxFilter;
use ats_sqlite::store::build_query_sql;
use ats_sqlite::SqliteStore;

/// Every filter shape: each name absent, one value or two, with and without
/// source, a start and an end.
fn shapes() -> Vec<(String, AxFilter)> {
    let counts = [0usize, 1, 2];
    let names = |n: usize, k: &str| (0..n).map(|i| format!("{k}{i}")).collect::<Vec<_>>();
    let mut out = Vec::new();
    for s in counts {
        for p in counts {
            for c in counts {
                for a in counts {
                    for source in [false, true] {
                        for start in [false, true] {
                            for end in [false, true] {
                                let name = format!(
                                    "subjects={s} predicates={p} contexts={c} actors={a} source={} start={} end={}",
                                    source as u8, start as u8, end as u8
                                );
                                out.push((
                                    name,
                                    AxFilter {
                                        subjects: names(s, "s"),
                                        predicates: names(p, "p"),
                                        contexts: names(c, "c"),
                                        actors: names(a, "a"),
                                        source: source.then(|| "src".to_string()),
                                        time_start: start.then_some(1_000),
                                        time_end: end.then_some(2_000),
                                        limit: 30,
                                        ..AxFilter::default()
                                    },
                                ));
                            }
                        }
                    }
                }
            }
        }
    }
    out
}

/// Each distinct plan, with the shapes that are planned that way.
fn plans() -> BTreeMap<Vec<String>, Vec<String>> {
    let store = SqliteStore::in_memory().unwrap();
    let mut plans: BTreeMap<Vec<String>, Vec<String>> = BTreeMap::new();
    for (name, filter) in shapes() {
        let (sql, params) = build_query_sql(&filter);
        let mut stmt = store
            .connection()
            .prepare(&format!("EXPLAIN QUERY PLAN {sql}"))
            .unwrap();
        let plan: Vec<String> = stmt
            .query_map(rusqlite::params_from_iter(params.iter()), |row| {
                row.get::<_, String>(3)
            })
            .unwrap()
            .map(|step| step.unwrap())
            .collect();
        plans.entry(plan).or_default().push(name);
    }
    for (plan, names) in &plans {
        println!("{} shape(s):", names.len());
        for name in names {
            println!("  {name}");
        }
        for step in plan {
            println!("    {step}");
        }
    }
    plans
}

/// The steps of a plan that read a table of attestations without an index.
fn unindexed(plan: &[String]) -> Vec<&String> {
    plan.iter()
        .filter(|step| {
            let table = ["SCAN att", "SCAN j", "SCAN attestation"]
                .iter()
                .any(|scan| step.starts_with(scan));
            (table && !step.contains("USING")) || step.contains("AUTOMATIC")
        })
        .collect()
}

#[test]
fn every_shape_reads_the_attestation_tables_through_an_index() {
    let mut refused = Vec::new();
    for (plan, names) in plans() {
        let steps = unindexed(&plan);
        if !steps.is_empty() {
            refused.push(format!("{names:?}: {steps:?}"));
        }
    }
    assert!(refused.is_empty(), "{}", refused.join("\n"));
}

/// The plans as written, one block per plan: its shapes, then its steps.
fn written(plans: &BTreeMap<Vec<String>, Vec<String>>) -> String {
    let mut out = String::new();
    for (plan, names) in plans {
        for name in names {
            out.push_str(&format!("{name}\n"));
        }
        for step in plan {
            out.push_str(&format!("    {step}\n"));
        }
        out.push('\n');
    }
    out
}

/// "i dont know ???" / "I dont know but i still wish to move past this" / "or forwards"
///
/// 「[Opus 5.5] Whether a plan's sort costs anything is for ats-dev bench replay to measure;」
/// 「[Opus 5.5] this holds the plans as they are, so a change to any of them is seen.」
/// `PLANS_WRITE=1` rewrites tests/plans.txt.
#[test]
fn every_shape_is_planned_as_tests_plans_txt_says() {
    let path = concat!(env!("CARGO_MANIFEST_DIR"), "/tests/plans.txt");
    let now = written(&plans());
    if std::env::var_os("PLANS_WRITE").is_some() {
        std::fs::write(path, &now).unwrap();
    }
    let held = std::fs::read_to_string(path).unwrap_or_default();
    assert!(
        held == now,
        "a plan is not what tests/plans.txt says; PLANS_WRITE=1 rewrites it, git diff shows which"
    );
}
