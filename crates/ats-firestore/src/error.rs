//! 「[Opus 5.6] Error type for the Firestore storage backend.」

// 「[Opus 5.6] No variant holds a sentence and the type has no Display, so collapsing an」
// 「[Opus 5.6] error into text does not compile. What Google answered rides whole.」

pub type Result<T> = std::result::Result<T, FirestoreError>;

/// 「[Opus 5.6] A write Google refused out of a batch it answered.」
#[derive(Debug)]
pub struct Refusal {
    pub document: String,
    pub code: i64,
    pub message: String,
}

/// 「[Opus 5.6] No `Display`: the one way out is `sacred`, typed to typed.」
#[derive(Debug)]
pub enum FirestoreError {
    /// 「[Opus 5.6] Firestore was not reached, or its answer did not arrive whole.」
    Unreached {
        asked: String,
        source: ureq::Error,
    },
    /// 「[Opus 5.6] Firestore answered, and refused what was asked.」
    Refused {
        asked: String,
        http: u16,
        body: String,
    },
    /// 「[Opus 5.6] Firestore answered in a shape this crate does not know.」
    Unread {
        asked: String,
        source: serde_json::Error,
        body: String,
    },
    /// 「[Opus 5.6] Firestore took a batch and answered for another number of writes.」
    Unanswered {
        writes: usize,
        answered: usize,
    },
    /// 「[Opus 5.6] Firestore took a batch and refused some of its writes.」
    Unwritten {
        writes: usize,
        refused: Vec<Refusal>,
    },
    /// 「[Opus 5.6] A document under a namespace's attestations lacks what one says.」
    NotAnAttestation {
        document: String,
        field: &'static str,
    },
    NotWhole {
        document: String,
        field: &'static str,
        said: String,
        source: std::num::ParseIntError,
    },
    NotBytes {
        document: String,
        field: &'static str,
        source: base64::DecodeError,
    },
    Serde(serde_json::Error),
    /// 「[Opus 5.6] Not what Google lets a project be called.」
    BadProject {
        value: String,
    },
    /// 「[Opus 5.6] A namespace names a document, which is never empty.」
    NoNamespace,
    /// 「[Opus 5.6] A call panicked holding the token.」
    Poisoned,
    /// 「[Opus 5.6] The store trait's own error, crossing the FFI.」
    Store(ats::storage::StoreError),
    /// 「[Opus 5.6] An argument handed over the FFI was not a string.」
    BadArgument {
        call: &'static str,
        argument: &'static str,
        source: qntx_ffi_common::CStrError,
    },
}

/// 「[Opus 5.6] The surface every error from this crate names.」
pub const SURFACE: &str = "ats-firestore";

static HERE: sacred_error::Origin = sacred_error::Origin::new(SURFACE, qntx_ffi_common::store::now);

/// 「[Opus 5.6] What Google says under `field` of a refusal. A query's is in a list.」
fn said(body: &str, field: &str) -> Option<String> {
    let answer: serde_json::Value = serde_json::from_str(body).ok()?;
    let error = answer.pointer("/error").or(answer.pointer("/0/error"))?;
    Some(error.get(field)?.as_str()?.to_string())
}

impl FirestoreError {
    /// 「[Opus 5.6] Google's name for why it refused, such as `RESOURCE_EXHAUSTED` once the」
    /// 「[Opus 5.6] day's free amount is spent.」
    pub fn status(&self) -> Option<String> {
        match self {
            FirestoreError::Refused { body, .. } => said(body, "status"),
            _ => None,
        }
    }

    fn region(&self) -> &'static str {
        match self {
            FirestoreError::Unreached { .. } => "unreached",
            FirestoreError::Refused { .. } => "refused",
            FirestoreError::Unread { .. } => "unread",
            FirestoreError::Unanswered { .. } => "unanswered",
            FirestoreError::Unwritten { .. } => "unwritten",
            FirestoreError::NotAnAttestation { .. }
            | FirestoreError::NotWhole { .. }
            | FirestoreError::NotBytes { .. } => "not-an-attestation",
            FirestoreError::Serde(_) => "serde",
            FirestoreError::BadProject { .. } => "bad-project",
            FirestoreError::NoNamespace => "no-namespace",
            FirestoreError::Poisoned => "poisoned",
            FirestoreError::Store(e) => match e {
                ats::storage::StoreError::AlreadyExists(_) => "already-exists",
                ats::storage::StoreError::NotFound(_) => "not-found",
                ats::storage::StoreError::Unwritable(_) => qntx_ffi_common::store::UNWRITABLE,
                ats::storage::StoreError::InvalidData(_) => "invalid-data",
                ats::storage::StoreError::Backend(_) => "backend",
                ats::storage::StoreError::Query(_) => "query",
                ats::storage::StoreError::Serialization(_) => "serialization",
            },
            FirestoreError::BadArgument { .. } => "bad-argument",
        }
    }

    fn title(&self) -> String {
        match self {
            FirestoreError::Unreached { asked, .. } => format!("firestore did not answer {asked}"),
            FirestoreError::Refused { asked, http, .. } => match self.status() {
                Some(status) => format!("firestore refused {asked}: {status}"),
                None => format!("firestore refused {asked}: {http}"),
            },
            FirestoreError::Unread { asked, .. } => {
                format!("what firestore answered {asked} did not read")
            }
            FirestoreError::Unanswered { writes, answered } => {
                format!("firestore was sent {writes} writes and answered for {answered}")
            }
            FirestoreError::Unwritten { writes, refused } => {
                format!("firestore refused {} of {writes} writes", refused.len())
            }
            FirestoreError::NotAnAttestation { document, field } => {
                format!("{document} says no {field} an attestation can be read from")
            }
            FirestoreError::NotWhole {
                document,
                field,
                said,
                ..
            } => format!("the {field} of {document} is {said}"),
            FirestoreError::NotBytes {
                document, field, ..
            } => format!("the {field} of {document} did not decode"),
            FirestoreError::Serde(_) => "JSON did not serialize".to_string(),
            FirestoreError::BadProject { value } => {
                format!("{value:?} is not what a Google project is called")
            }
            FirestoreError::NoNamespace => "a namespace without a name has no record".to_string(),
            FirestoreError::Poisoned => "a call panicked holding the token".to_string(),
            FirestoreError::Store(e) => e.to_string(),
            FirestoreError::BadArgument { call, argument, .. } => {
                format!("{call} was handed {argument} that is not a string")
            }
        }
    }

    /// 「[Opus 5.6] The other side's own words, kept apart from the title.」
    fn why(&self) -> String {
        match self {
            FirestoreError::Unreached { source, .. } => source.to_string(),
            FirestoreError::Refused { body, .. } => {
                said(body, "message").unwrap_or_else(|| body.clone())
            }
            FirestoreError::Unread { source, .. } | FirestoreError::Serde(source) => {
                source.to_string()
            }
            FirestoreError::Unwritten { refused, .. } => refused
                .iter()
                .map(|one| format!("{}: {} ({})", one.document, one.message, one.code))
                .collect::<Vec<_>>()
                .join("\n"),
            FirestoreError::NotWhole { source, .. } => source.to_string(),
            FirestoreError::NotBytes { source, .. } => source.to_string(),
            FirestoreError::BadArgument { source, .. } => source.to_string(),
            FirestoreError::Unanswered { .. }
            | FirestoreError::NotAnAttestation { .. }
            | FirestoreError::BadProject { .. }
            | FirestoreError::NoNamespace
            | FirestoreError::Poisoned
            | FirestoreError::Store(_) => String::new(),
        }
    }

    fn location(&self) -> Option<String> {
        match self {
            FirestoreError::Unreached { asked, .. }
            | FirestoreError::Refused { asked, .. }
            | FirestoreError::Unread { asked, .. } => Some(asked.clone()),
            FirestoreError::NotAnAttestation { document, .. }
            | FirestoreError::NotWhole { document, .. }
            | FirestoreError::NotBytes { document, .. } => Some(document.clone()),
            FirestoreError::Unanswered { .. }
            | FirestoreError::Unwritten { .. }
            | FirestoreError::Serde(_)
            | FirestoreError::BadProject { .. }
            | FirestoreError::NoNamespace
            | FirestoreError::Poisoned
            | FirestoreError::Store(_)
            | FirestoreError::BadArgument { .. } => None,
        }
    }

    fn spoke(&self) -> Option<&'static str> {
        match self {
            FirestoreError::Unreached { .. } => Some("ureq"),
            FirestoreError::Refused { .. } | FirestoreError::Unwritten { .. } => Some("firestore"),
            FirestoreError::Unread { .. } | FirestoreError::Serde(_) => Some("serde_json"),
            FirestoreError::NotWhole { .. } => Some("std::num"),
            FirestoreError::NotBytes { .. } => Some("base64"),
            FirestoreError::Store(_) => Some("ats"),
            FirestoreError::BadArgument { .. } => Some("qntx-ffi-common"),
            FirestoreError::Unanswered { .. }
            | FirestoreError::NotAnAttestation { .. }
            | FirestoreError::BadProject { .. }
            | FirestoreError::NoNamespace
            | FirestoreError::Poisoned => None,
        }
    }

    /// 「[Opus 5.6] The one typed value this crosses every layer as. `ffi_call` names the」
    /// 「[Opus 5.6] C function it left through, and is None inside the crate.」
    pub fn sacred(self, ffi_call: Option<&str>) -> sacred_error::Error {
        let mut what = sacred_error::What::new(
            sacred_error::Severity::Error,
            SURFACE,
            self.title(),
            self.why(),
        );
        what.context.region = Some(self.region().to_string());
        what.ffi_call = ffi_call.map(str::to_string);
        what.location = self.location();
        // 「[Opus 5.6] Who said the why, when it is not this crate.」
        if let Some(spoke) = self.spoke() {
            what.trace.push(format!("{spoke} said so"));
        }
        // 「[Opus 5.6] The whole value, so nothing in it is lost on the way.」
        what.raw = Some(format!("{self:?}"));
        HERE.make(what)
    }

    /// 「[Opus 5.6] The sacred value as the bytes that cross the FFI. An error that does」
    /// 「[Opus 5.6] not serialize crosses as a JSON string saying so, with its title, which」
    /// 「[Opus 5.6] the Go side keeps whole as unshaped.」
    pub fn sacred_json(self, ffi_call: Option<&str>) -> String {
        let sacred = self.sacred(ffi_call);
        match serde_json::to_string(&sacred) {
            Ok(json) => json,
            Err(e) => serde_json::Value::String(format!(
                "{} (and the error itself did not serialize: {e})",
                sacred.title()
            ))
            .to_string(),
        }
    }
}

#[cfg(test)]
mod tests {
    use super::*;

    fn refused(body: &str) -> FirestoreError {
        FirestoreError::Refused {
            asked: "POST x".to_string(),
            http: 429,
            body: body.to_string(),
        }
    }

    #[test]
    fn a_refusal_carries_googles_own_words() {
        for body in [
            r#"{"error":{"code":429,"message":"Quota exceeded.","status":"RESOURCE_EXHAUSTED"}}"#,
            r#"[{"error":{"code":429,"message":"Quota exceeded.","status":"RESOURCE_EXHAUSTED"}}]"#,
        ] {
            let e = refused(body);
            assert_eq!(e.title(), "firestore refused POST x: RESOURCE_EXHAUSTED");
            assert_eq!(e.why(), "Quota exceeded.");
        }
    }

    #[test]
    fn a_refusal_google_did_not_word_is_said_as_it_came() {
        assert_eq!(refused("<html>").why(), "<html>");
        assert_eq!(refused("<html>").title(), "firestore refused POST x: 429");
    }
}
