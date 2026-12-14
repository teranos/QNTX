//! A store's refusal as it crosses the FFI: the sacred shape, so the caller on
//! the other side reads the kind of refusal from its region rather than its
//! wording.

use ats::storage::StoreError;
use sacred_error::{Origin, Severity, What};

/// 「[Opus 5.5] A refusal that is the trait's own is made here, whichever store it left.」
static HERE: Origin = Origin::new("qntx-ffi-common", now);

/// 「[Opus 5.5] The time as RFC 3339 writes one, and empty from a clock before 1970.」
pub fn now() -> String {
    std::time::SystemTime::now()
        .duration_since(std::time::UNIX_EPOCH)
        .map(|since| rfc3339(since.as_millis()))
        .unwrap_or_default()
}

/// 「[Opus 5.5] Days since 1970 as a date: Howard Hinnant's civil_from_days, for days not before it.」
fn rfc3339(millis: u128) -> String {
    let seconds = millis / 1000;
    let z = seconds / 86_400 + 719_468;
    let era = z / 146_097;
    let doe = z % 146_097;
    let yoe = (doe - doe / 1_460 + doe / 36_524 - doe / 146_096) / 365;
    let doy = doe - (365 * yoe + yoe / 4 - yoe / 100);
    let mp = (5 * doy + 2) / 153;
    let day = doy - (153 * mp + 2) / 5 + 1;
    let month = if mp < 10 { mp + 3 } else { mp - 9 };
    let year = yoe + era * 400 + u128::from(month <= 2);
    format!(
        "{year:04}-{month:02}-{day:02}T{:02}:{:02}:{:02}.{:03}Z",
        seconds / 3_600 % 24,
        seconds / 60 % 60,
        seconds % 60,
        millis % 1000
    )
}

/// The region of a refusal `Attestation::writable` made: the caller was told
/// what no store takes, and asking again unchanged is refused again.
pub const UNWRITABLE: &str = "unwritable";

/// The trait's error as the sacred shape. A `Backend` already carries the
/// shape as its string; the trait's own variants are built into one here.
pub fn sacred(e: StoreError, surface: &str, call: &str) -> String {
    let region = match &e {
        StoreError::AlreadyExists(_) => "already-exists",
        StoreError::NotFound(_) => "not-found",
        StoreError::Unwritable(_) => UNWRITABLE,
        StoreError::InvalidData(_) => "invalid-data",
        StoreError::Backend(_) => "backend",
        StoreError::Query(_) => "query",
        StoreError::Serialization(_) => "serialization",
    };
    if let StoreError::Backend(json) = &e {
        if serde_json::from_str::<sacred_error::Error>(json).is_ok() {
            return json.clone();
        }
    }
    let mut what = What::new(Severity::Error, surface, e.to_string(), "");
    what.context.region = Some(region.to_string());
    what.raw = Some(format!("{e:?}"));
    what.ffi_call = Some(call.to_string());
    let sacred = HERE.make(what);
    // Strings and a few enums: there is nothing in it that does not encode.
    // Were there, the text still crosses, unshaped, and is read as it came.
    match serde_json::to_string(&sacred) {
        Ok(json) => json,
        Err(why) => format!(
            "{} (and it did not encode as the sacred shape: {why})",
            sacred.title()
        ),
    }
}

#[cfg(test)]
mod rfc3339_tests {
    use super::rfc3339;

    #[test]
    fn a_time_is_written_as_a_date() {
        for (millis, date) in [
            (0, "1970-01-01T00:00:00.000Z"),
            (951_827_696_789, "2000-02-29T12:34:56.789Z"),
            (1_709_251_199_999, "2024-02-29T23:59:59.999Z"),
            (1_709_251_200_000, "2024-03-01T00:00:00.000Z"),
            (4_107_542_400_000, "2100-03-01T00:00:00.000Z"),
        ] {
            assert_eq!(rfc3339(millis), date);
        }
    }
}
