//! 「[Opus 5.6] An attestation as a Firestore document, and back.」
//!
//! 「[Opus 5.6] The document carries `timestamp`, which Firestore indexes, and」
//! 「[Opus 5.6] `attestation`, everything the attestation says, which it does not」
//! 「[Opus 5.6] (`FirestoreStore::open`).」

use std::collections::{BTreeMap, HashMap};

use ats::attestation::Attestation;
use base64::prelude::{Engine, BASE64_STANDARD};
use percent_encoding::{utf8_percent_encode, AsciiSet, NON_ALPHANUMERIC};
use serde::{Deserialize, Serialize};

use crate::error::{FirestoreError, Result};

/// 「[Opus 5.6] The most attributes a document carries itself, in bytes of their JSON. A」
/// 「[Opus 5.6] document is at most 1 MiB, and what `Attestation::writable` lets the names」
/// 「[Opus 5.6] come to, 100 of 1000 bytes in each of four fields, has to fit beside them.」
pub const WHOLE: usize = 600_000;

/// 「[Opus 5.6] The most one piece carries of attributes past `WHOLE`.」
const PIECE: usize = 1_000_000;

/// 「[Opus 5.6] A value as Firestore's REST API writes one.」
#[derive(Debug, Clone, PartialEq, Serialize, Deserialize)]
#[serde(rename_all = "camelCase")]
pub enum Value {
    StringValue(String),
    /// 「[Opus 5.6] An int64, which their JSON writes as a string.」
    IntegerValue(String),
    BytesValue(String),
    ArrayValue(List),
    MapValue(Fields),
}

/// 「[Opus 5.6] An empty list comes back without its `values`, and an empty map without its」
/// 「[Opus 5.6] `fields`.」
#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct List {
    #[serde(default)]
    values: Vec<Value>,
}

#[derive(Debug, Clone, PartialEq, Default, Serialize, Deserialize)]
pub struct Fields {
    #[serde(default)]
    fields: BTreeMap<String, Value>,
}

impl Fields {
    pub fn map(&self) -> &BTreeMap<String, Value> {
        &self.fields
    }
}

/// 「[Opus 5.6] A document as Firestore answers one.」
#[derive(Debug, Deserialize)]
pub struct Document {
    pub name: String,
    #[serde(flatten)]
    said: Fields,
}

/// 「[Opus 5.6] Where the JSON of an attestation's attributes goes: in its own document, or」
/// 「[Opus 5.6] in pieces under it.」
#[derive(Debug, PartialEq)]
pub enum Attributes<'a> {
    Here(&'a str),
    Pieces(Vec<&'a str>),
}

/// 「[Opus 5.6] An id as the name of a document. Firestore takes no `/` in one, and keeps」
/// 「[Opus 5.6] `.`, `..` and `__x__` for itself, so what is not a letter, a digit or `-` is」
/// 「[Opus 5.6] percent-encoded. The id itself is read from the document.」
pub fn named(id: &str) -> String {
    const PLAIN: &AsciiSet = &NON_ALPHANUMERIC.remove(b'-');
    utf8_percent_encode(id, PLAIN).to_string()
}

/// 「[Opus 5.6] Attributes as their attestation's document carries them, cut when it has no」
/// 「[Opus 5.6] room for them.」
pub fn cut(attributes: &str) -> Attributes<'_> {
    if attributes.len() <= WHOLE {
        return Attributes::Here(attributes);
    }
    let mut pieces = Vec::new();
    let mut rest = attributes;
    while !rest.is_empty() {
        // 「[Opus 5.6] A character is at most four bytes, so one ends within four of PIECE.」
        let split = (0..4).find_map(|back| rest.split_at_checked(PIECE.saturating_sub(back)));
        let (piece, left) = split.unwrap_or((rest, ""));
        pieces.push(piece);
        rest = left;
    }
    Attributes::Pieces(pieces)
}

fn text(s: &str) -> Value {
    Value::StringValue(s.to_string())
}

fn whole(n: i64) -> Value {
    Value::IntegerValue(n.to_string())
}

fn texts(all: &[String]) -> Value {
    Value::ArrayValue(List {
        values: all.iter().map(|one| text(one)).collect(),
    })
}

/// 「[Opus 5.6] The fields of an attestation's document.」
pub fn fields(a: &Attestation, attributes: &Attributes) -> Fields {
    let mut said = BTreeMap::from([
        ("id".to_string(), text(&a.id)),
        ("subjects".to_string(), texts(&a.subjects)),
        ("predicates".to_string(), texts(&a.predicates)),
        ("contexts".to_string(), texts(&a.contexts)),
        ("actors".to_string(), texts(&a.actors)),
        ("source".to_string(), text(&a.source)),
        ("created_at".to_string(), whole(a.created_at)),
    ]);
    match attributes {
        Attributes::Here(json) => said.insert("attributes".to_string(), text(json)),
        Attributes::Pieces(cut) => said.insert(
            "pieces".to_string(),
            Value::IntegerValue(cut.len().to_string()),
        ),
    };
    if let Some(signature) = &a.signature {
        let signature = Value::BytesValue(BASE64_STANDARD.encode(signature));
        said.insert("signature".to_string(), signature);
    }
    if let Some(did) = &a.signer_did {
        said.insert("signer_did".to_string(), text(did));
    }
    Fields {
        fields: BTreeMap::from([
            ("timestamp".to_string(), whole(a.timestamp)),
            (
                "attestation".to_string(),
                Value::MapValue(Fields { fields: said }),
            ),
        ]),
    }
}

/// 「[Opus 5.6] The fields of one piece.」
pub fn piece(json: &str) -> Fields {
    Fields {
        fields: BTreeMap::from([("text".to_string(), text(json))]),
    }
}

impl Document {
    fn lacks(&self, field: &'static str) -> FirestoreError {
        FirestoreError::NotAnAttestation {
            document: self.name.clone(),
            field,
        }
    }

    /// 「[Opus 5.6] What the attestation says under `field`.」
    fn says(&self, field: &'static str) -> Result<&Value> {
        self.may_say(field).ok_or_else(|| self.lacks(field))
    }

    fn may_say(&self, field: &str) -> Option<&Value> {
        match self.said.fields.get("attestation") {
            Some(Value::MapValue(said)) => said.fields.get(field),
            _ => None,
        }
    }

    fn text(&self, field: &'static str) -> Result<String> {
        match self.says(field)? {
            Value::StringValue(s) => Ok(s.clone()),
            _ => Err(self.lacks(field)),
        }
    }

    fn texts(&self, field: &'static str) -> Result<Vec<String>> {
        let Value::ArrayValue(list) = self.says(field)? else {
            return Err(self.lacks(field));
        };
        list.values
            .iter()
            .map(|value| match value {
                Value::StringValue(s) => Ok(s.clone()),
                _ => Err(self.lacks(field)),
            })
            .collect()
    }

    fn whole<N: std::str::FromStr<Err = std::num::ParseIntError>>(
        &self,
        field: &'static str,
        value: Option<&Value>,
    ) -> Result<N> {
        match value {
            Some(Value::IntegerValue(n)) => n.parse().map_err(|source| FirestoreError::NotWhole {
                document: self.name.clone(),
                field,
                said: n.clone(),
                source,
            }),
            _ => Err(self.lacks(field)),
        }
    }

    pub fn id(&self) -> Result<String> {
        self.text("id")
    }

    pub fn timestamp(&self) -> Result<i64> {
        self.whole("timestamp", self.said.fields.get("timestamp"))
    }

    /// 「[Opus 5.6] How many pieces its attributes are in, 0 for one carrying them itself.」
    pub fn pieces(&self) -> Result<usize> {
        match self.may_say("pieces") {
            None => Ok(0),
            said => self.whole("pieces", said),
        }
    }

    /// 「[Opus 5.6] What a piece carries.」
    pub fn piece(&self) -> Result<&str> {
        match self.said.fields.get("text") {
            Some(Value::StringValue(s)) => Ok(s),
            _ => Err(self.lacks("text")),
        }
    }

    /// 「[Opus 5.6] The JSON of the attributes the document carries itself.」
    pub fn attributes(&self) -> Result<String> {
        self.text("attributes")
    }

    /// 「[Opus 5.6] The attestation the document is, with the attributes this JSON says.」
    pub fn attestation(&self, attributes: &str) -> Result<Attestation> {
        let attributes = serde_json::from_str::<HashMap<String, serde_json::Value>>(attributes)
            .map_err(FirestoreError::Serde)?;
        let signature = match self.may_say("signature") {
            None => None,
            Some(Value::BytesValue(bytes)) => Some(BASE64_STANDARD.decode(bytes).map_err(
                |source| FirestoreError::NotBytes {
                    document: self.name.clone(),
                    field: "signature",
                    source,
                },
            )?),
            Some(_) => return Err(self.lacks("signature")),
        };
        let signer_did = match self.may_say("signer_did") {
            None => None,
            Some(_) => Some(self.text("signer_did")?),
        };
        Ok(Attestation {
            id: self.id()?,
            subjects: self.texts("subjects")?,
            predicates: self.texts("predicates")?,
            contexts: self.texts("contexts")?,
            actors: self.texts("actors")?,
            timestamp: self.timestamp()?,
            source: self.text("source")?,
            attributes,
            created_at: self.whole("created_at", self.may_say("created_at"))?,
            signature,
            signer_did,
        })
    }
}

#[cfg(test)]
#[allow(clippy::unwrap_used, clippy::indexing_slicing, clippy::panic)]
mod tests {
    use super::*;

    #[test]
    fn what_firestore_keeps_for_itself_is_not_a_name() {
        for id in [".", "..", "__id__", "a/b", "é"] {
            let name = named(id);
            assert!(
                name.bytes()
                    .all(|b| b.is_ascii_alphanumeric() || b == b'-' || b == b'%'),
                "{id} became {name}"
            );
        }
        assert_eq!(named("AS-550e8400"), "AS-550e8400");
        assert_ne!(named("a/b"), named("a%2Fb"));
    }

    #[test]
    fn attributes_a_document_has_room_for_are_not_cut() {
        let most = "x".repeat(WHOLE);
        assert_eq!(cut(&most), Attributes::Here(&most));
    }

    #[test]
    fn attributes_past_that_are_cut_between_characters() {
        let past = "x".repeat(WHOLE + 1);
        assert_eq!(cut(&past), Attributes::Pieces(vec![past.as_str()]));

        // 「[Opus 5.6] Three bytes each, so PIECE falls inside one.」
        let long = "€".repeat(1_000_000);
        let Attributes::Pieces(pieces) = cut(&long) else {
            panic!("three million bytes were not cut");
        };
        assert_eq!(pieces.len(), 4);
        assert!(pieces.iter().all(|piece| piece.len() <= PIECE));
        assert_eq!(pieces.concat(), long);
    }

    #[test]
    fn an_attestation_comes_back_from_its_document_as_it_was() {
        let a = Attestation {
            id: "AS-1".to_string(),
            subjects: vec!["ALICE".to_string(), String::new()],
            predicates: vec!["knows".to_string()],
            contexts: Vec::new(),
            actors: vec!["human:bob".to_string()],
            timestamp: i64::MIN,
            source: "test".to_string(),
            attributes: HashMap::from([("k".to_string(), serde_json::json!([[1.5, null], {}]))]),
            created_at: i64::MAX,
            signature: Some(vec![0, 255]),
            signer_did: Some("did:key:z".to_string()),
        };
        let json = serde_json::to_string(&a.attributes).unwrap();
        let mut document = serde_json::to_value(fields(&a, &cut(&json))).unwrap();
        document["name"] = serde_json::json!("documents/AS-1");
        let document: Document = serde_json::from_value(document).unwrap();
        assert_eq!(document.pieces().unwrap(), 0);
        let attributes = document.attributes().unwrap();
        assert_eq!(document.attestation(&attributes).unwrap(), a);
    }
}
