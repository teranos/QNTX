//! What a namespace is, and what a location holds (ADR-026). A namespace is
//! defined by its `ns.toml`, which root writes and no deployment manages.

use serde::{Deserialize, Serialize};

use crate::error::{DuckdbError, Name, Object, Refusal, Result};
use crate::namespace;
use crate::objects::{Asked, Objects};

/// What `ns.toml` says. The owner is an identity inside QNTX; the DID you show
/// to prove you reach that identity is outside QNTX and is not written here.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Definition {
    pub owner: String,
    pub enabled: bool,
    pub created_at: String,
    /// Where its attestations are kept. A file written before a namespace
    /// had storage says nothing of it, and reads as none.
    #[serde(default)]
    pub record: Record,
}

/// "what I want is for a Namespace to begin life dbless and enable either
/// SQLite or parquet or Supabase later on"
///
/// A namespace's storage, as its `[record]` says. Every kind lands its writes
/// in the namespace's SQLite file first (ADR-037); the kind is what that file
/// sends to. None is no storage: a namespace that has none is not opened.
#[derive(Debug, Clone, Default, PartialEq, Eq, Serialize, Deserialize)]
#[serde(tag = "kind", rename_all = "lowercase", deny_unknown_fields)]
pub enum Record {
    #[default]
    None,
    /// The SQLite file alone, on the node that holds it.
    Sqlite,
    /// Parquet at this location.
    Parquet,
    /// Postgres, at the connection string `url` names: an ssm:// or env:
    /// reference, never the password itself.
    Postgres { url: String },
    /// 「[Opus 5.6] Azure SQL, at the database `url` names, as」
    /// 「[Opus 5.6] `<server>.database.windows.net/<database>`. It carries no secret.」
    AzureSql { url: String },
    /// 「[Opus 5.6] Firestore, in the default database of the Google project named.」
    Firestore { project: String },
}

/// A namespace as found at a location: its name, what its `ns.toml` says when
/// it has one, and the kinds it holds.
#[derive(Debug, Clone, PartialEq, Eq, Serialize, Deserialize)]
#[serde(deny_unknown_fields)]
pub struct Namespace {
    pub name: String,
    pub definition: Option<Definition>,
    /// 「[Opus 5.6] Why its `ns.toml` did not read, as an error leaves this crate. One with」
    /// 「[Opus 5.6] a reason here has a definition nobody knows, which is not having none.」
    pub unread: Option<String>,
    pub kinds: Vec<String>,
}

/// The file a namespace is defined by, at the root of the namespace.
const NS_FILE: &str = "ns.toml";

/// Where the definition of `name` lives.
fn ns_file(location: &str, name: &str) -> String {
    format!("{}/{NS_FILE}", namespace::root(location, name))
}

/// Namespace management at a storage location.
pub struct NamespaceStore {
    location: String,
    objects: Objects,
    /// 「[Opus 5.5] The node's default namespace, as the node named it (ADR-026).」
    default: String,
}

impl NamespaceStore {
    /// 「[Opus 5.5] Open management for the location holding the namespaces. The argument」
    /// 「[Opus 5.5] `default` is the node's default namespace, as the node named it (ADR-026).」
    pub fn open(location: impl Into<String>, default: impl Into<String>) -> Result<Self> {
        let location = location.into();
        let default = default.into();
        check_name(&default)?;
        if location.contains('\'') {
            return Err(DuckdbError::BadName {
                which: Name::Location,
                value: location,
                why: Refusal::CarriesAQuote,
            });
        }

        Ok(Self {
            objects: Objects::open(&location)?,
            location,
            default,
        })
    }

    /// The requests this store has made of its location since it opened.
    /// One listing spans every namespace, so this is the node's, not a
    /// namespace's.
    pub fn asked(&self) -> Vec<Asked> {
        self.objects.asked()
    }

    /// Every namespace at this location: the ones defined by an `ns.toml`, and
    /// the ones that only hold objects, which are real and so are listed.
    pub fn list(&self) -> Result<Vec<Namespace>> {
        let base = namespace::root(&self.location, "");
        let base = base.trim_end_matches('/');

        let mut found = self.kinds_held(base)?;
        for (name, said) in self.definitions(base)? {
            let (definition, unread) = match said {
                Ok(definition) => (Some(definition), None),
                Err(e) => (None, Some(e.sacred_json("duckdb_namespaces_list"))),
            };
            match found.iter_mut().find(|n| n.name == name) {
                Some(existing) => {
                    existing.definition = definition;
                    existing.unread = unread;
                }
                None => found.push(Namespace {
                    name,
                    definition,
                    unread,
                    kinds: Vec::new(),
                }),
            }
        }

        found.sort_by(|a, b| a.name.cmp(&b.name));
        for ns in &mut found {
            ns.kinds.sort();
        }
        Ok(found)
    }

    /// Every object under the location, listed once and kept: the kinds and
    /// the definitions are both read off it.
    fn paths(&self, base: &str) -> Result<Vec<String>> {
        self.objects.list(Object::Namespaces, base)
    }

    /// What each namespace holds, from the objects under it. An unreachable
    /// location and a location holding nothing are different answers, and an
    /// empty list for both says the second.
    fn kinds_held(&self, base: &str) -> Result<Vec<Namespace>> {
        let mut found: Vec<Namespace> = Vec::new();
        for path in self.paths(base)? {
            let Some((name, kind)) = split_namespace_kind(base, &path) else {
                continue;
            };
            match found.iter_mut().find(|n| n.name == name) {
                Some(existing) => {
                    if !existing.kinds.contains(&kind) {
                        existing.kinds.push(kind);
                    }
                }
                None => found.push(Namespace {
                    name,
                    definition: None,
                    unread: None,
                    kinds: vec![kind],
                }),
            }
        }
        Ok(found)
    }

    /// 「[Opus 5.6] Every `ns.toml` under `base`, as it was found and what it holds, or why」
    /// 「[Opus 5.6] it was not fetched.」
    fn contents(&self, base: &str) -> Result<Vec<(String, String, Result<String>)>> {
        let mut found = Vec::new();
        for path in self.paths(base)? {
            let Some(name) = definition_of(base, &path) else {
                continue;
            };
            let content = match self.objects.get(Object::NamespaceDefinition, &path) {
                Ok(Some(bytes)) => Ok(String::from_utf8_lossy(&bytes).into_owned()),
                Ok(None) => continue,
                Err(e) => Err(e),
            };
            found.push((name, path, content));
        }
        Ok(found)
    }

    /// 「[Opus 5.6] Every namespace that has an `ns.toml`, and what each one says or why it」
    /// 「[Opus 5.6] did not read. A node reads files a newer one wrote, and a kind of」
    /// 「[Opus 5.6] storage it does not know closes that namespace and none beside it.」
    fn definitions(&self, base: &str) -> Result<Vec<(String, Result<Definition>)>> {
        Ok(self
            .contents(base)?
            .into_iter()
            .map(|(name, path, content)| (name, content.and_then(|held| parse(&path, &held))))
            .collect())
    }

    /// What `name`'s `ns.toml` says. `None` is the file not being there, which
    /// is a lookup answering, not a lookup failing.
    ///
    /// Only this namespace's file is parsed. A neighbour whose file is torn is
    /// that neighbour's problem, and must not be what refuses a new name.
    pub fn definition(&self, name: &str) -> Result<Option<Definition>> {
        let path = ns_file(&self.location, name);
        match self.objects.get(Object::NamespaceDefinition, &path)? {
            Some(bytes) => Ok(Some(parse(&path, &String::from_utf8_lossy(&bytes))?)),
            None => Ok(None),
        }
    }

    /// Create `name` by writing the file that defines it. A name that is
    /// already defined is refused, not taken over.
    pub fn create(&self, name: &str, definition: &Definition) -> Result<()> {
        check_name(name)?;
        if self.definition(name)?.is_some() {
            return Err(DuckdbError::NamespaceExists {
                name: name.to_string(),
            });
        }

        // The bytes as rendered, plus the newline every ns.toml written so
        // far ends with.
        let body = format!("{}\n", render(definition)?);
        let path = ns_file(&self.location, name);
        self.objects
            .put(Object::NamespaceDefinition, &path, body.into_bytes())
    }

    /// Turn `name` on or off. The owner and the date it was made are read back
    /// and written again unchanged: this says whether a namespace is in
    /// service, and nothing about whose it is.
    ///
    /// A namespace with no `ns.toml` cannot be turned off, because nothing ever
    /// said it was on. Writing one here would define a namespace as a
    /// side-effect of disabling it.
    pub fn set_enabled(&self, name: &str, enabled: bool) -> Result<()> {
        check_name(name)?;
        // Disabled refuses reads (ADR-027), so a disabled system is a node that
        // cannot read who anybody is.
        if name == namespace::SYSTEM || name == self.default {
            return Err(DuckdbError::BadName {
                which: Name::NamespaceName,
                value: name.to_string(),
                why: Refusal::TheNodesOwn,
            });
        }
        let Some(current) = self.definition(name)? else {
            return Err(DuckdbError::NotFound {
                what: Object::NamespaceDefinition,
                id: name.to_string(),
                operation: "set enabled".to_string(),
            });
        };
        if current.enabled == enabled {
            return Ok(());
        }

        let body = format!("{}\n", render(&Definition { enabled, ..current })?);
        let path = ns_file(&self.location, name);
        self.objects
            .put(Object::NamespaceDefinition, &path, body.into_bytes())
    }

    /// Give `name` its storage. A namespace is given storage once, from none;
    /// the owner, whether it is enabled and the date it was made are written
    /// again unchanged.
    pub fn set_record(&self, name: &str, record: Record) -> Result<()> {
        check_name(name)?;
        let Some(current) = self.definition(name)? else {
            return Err(DuckdbError::NotFound {
                what: Object::NamespaceDefinition,
                id: name.to_string(),
                operation: "set record".to_string(),
            });
        };
        if current.record != Record::None {
            return Err(DuckdbError::BadName {
                which: Name::NamespaceName,
                value: name.to_string(),
                why: Refusal::StorageAlreadyGiven,
            });
        }

        let body = format!("{}\n", render(&Definition { record, ..current })?);
        let path = ns_file(&self.location, name);
        self.objects
            .put(Object::NamespaceDefinition, &path, body.into_bytes())
    }

    /// Move the attestations `name` holds into `into`, and answer how many
    /// files moved.
    ///
    /// They move as the files they are. A Parquet file under another
    /// namespace's prefix is read by that namespace's glob, so the rows arrive
    /// whole and nothing is rewritten to carry them.
    ///
    /// Only the attestations. A watcher is a standing instruction to react to
    /// something, and one carried into another namespace would fire on things
    /// it was never about; the same is true of a schedule. Data never leaves
    /// (ADR-027), and a standing instruction is not data.
    pub fn drain(&self, name: &str, into: &str) -> Result<usize> {
        check_name(name)?;
        check_name(into)?;
        if name == into {
            return Ok(0);
        }

        let from = namespace::prefix(&self.location, name, namespace::ATTESTATIONS);
        let to = namespace::prefix(&self.location, into, namespace::ATTESTATIONS);
        let mut held = self.objects.list(Object::Attestations, &from)?;
        held.sort();

        let mut moved = 0;
        for path in &held {
            let Some(leaf) = path.rsplit('/').next() else {
                continue;
            };
            // Read, write, then remove. A run that dies between the write and
            // the remove leaves the rows in both, which is a namespace holding
            // what it already gave away rather than rows nobody holds.
            let Some(body) = self.objects.get(Object::Attestations, path)? else {
                continue;
            };
            let landed = format!("{to}/{leaf}");
            self.objects.put(Object::Attestations, &landed, body)?;
            self.objects.delete(Object::Attestations, path)?;
            moved += 1;
        }
        Ok(moved)
    }

    /// Empty default without ending it. Answers how many files went.
    ///
    /// Everything a delete drains lands in default, so without this it is the
    /// one namespace that only ever grows. It comes back because it was never
    /// gone: the ns.toml stays, and a caller who names no namespace still
    /// arrives somewhere.
    ///
    /// This is the one place data leaves, which is why only default may be
    /// nuked and why the level that reaches it is ROOT's — the one you want on
    /// dev and not on prod (ADR-027).
    pub fn nuke(&self) -> Result<usize> {
        let prefix = namespace::prefix(&self.location, &self.default, namespace::ATTESTATIONS);
        let mut held = self.objects.list(Object::Attestations, &prefix)?;
        held.sort();

        let mut gone = 0;
        for path in &held {
            self.objects.delete(Object::Attestations, path)?;
            gone += 1;
        }
        Ok(gone)
    }

    /// Delete `name`, draining what it holds into default first.
    ///
    /// The two the node keeps for itself are refused here rather than only in
    /// the UI: system is the node and default is where a caller who names no
    /// namespace acts, and neither is a thing a press should be able to end.
    ///
    /// Enabled is refused too. Turning a namespace off is reversible and comes
    /// first, so a delete is never the first irreversible thing that happens to
    /// a namespace somebody is still working in.
    ///
    /// Not the grants. A role line lives in system with the namespace as its
    /// context, so it outlives the namespace and names reach into nothing.
    /// Nothing here touches them yet.
    pub fn delete(&self, name: &str) -> Result<()> {
        check_name(name)?;
        if name == namespace::SYSTEM || name == self.default {
            return Err(DuckdbError::BadName {
                which: Name::NamespaceName,
                value: name.to_string(),
                why: Refusal::TheNodesOwn,
            });
        }
        match self.definition(name)? {
            Some(definition) if definition.enabled => {
                return Err(DuckdbError::BadName {
                    which: Name::NamespaceName,
                    value: name.to_string(),
                    why: Refusal::StillEnabled,
                })
            }
            _ => {}
        }

        // What it holds goes to default before what is left goes. A delete that
        // ends the namespace and its attestations together would be the one
        // place a press makes data leave.
        self.drain(name, &self.default.clone())?;

        // Everything under the namespace, the definition last. A run that dies
        // partway leaves a namespace that still says what it is, so the next
        // one can finish it rather than find objects nothing defines.
        let root = namespace::root(&self.location, name);
        let ns_file = ns_file(&self.location, name);
        let mut held = self.objects.list(Object::Namespace, &root)?;
        held.sort();
        for path in held.iter().filter(|p| **p != ns_file) {
            self.objects.delete(Object::Namespace, path)?;
        }
        self.objects.delete(Object::NamespaceDefinition, &ns_file)
    }
}

/// Read what a `ns.toml` says. The path rides on the error because the file is
/// hand-written, and whoever wrote it needs to be told which one is wrong.
fn parse(path: &str, content: &str) -> Result<Definition> {
    toml::from_str(content).map_err(|source| DuckdbError::NotTOML {
        what: Object::NamespaceDefinition,
        path: path.to_string(),
        source: Box::new(source),
    })
}

/// Render a definition as the file. A value is written as it stands, so one
/// that would need escaping is refused rather than written as a value that
/// reads back different from what was asked for.
fn render(definition: &Definition) -> Result<String> {
    plain_enough("owner", &definition.owner)?;
    plain_enough("created_at", &definition.created_at)?;
    let record = match &definition.record {
        Record::None => "kind = \"none\"".to_string(),
        Record::Sqlite => "kind = \"sqlite\"".to_string(),
        Record::Parquet => "kind = \"parquet\"".to_string(),
        Record::Postgres { url } => {
            plain_enough("record.url", url)?;
            format!("kind = \"postgres\"\nurl = \"{url}\"")
        }
        Record::AzureSql { url } => {
            plain_enough("record.url", url)?;
            format!("kind = \"azuresql\"\nurl = \"{url}\"")
        }
        Record::Firestore { project } => {
            plain_enough("record.project", project)?;
            format!("kind = \"firestore\"\nproject = \"{project}\"")
        }
    };
    Ok(format!(
        "owner = \"{}\"\nenabled = {}\ncreated_at = \"{}\"\n\n[record]\n{record}",
        definition.owner, definition.enabled, definition.created_at
    ))
}

fn plain_enough(field: &str, value: &str) -> Result<()> {
    let bad = value.contains('"')
        || value.contains('\\')
        || value.contains('\n')
        || value.contains('\r')
        || value.contains('\t');
    if bad {
        return Err(DuckdbError::BadName {
            which: Name::DefinitionField,
            value: format!("{field} = {value:?}"),
            why: Refusal::CarriesAQuoteBackslashOrLineBreak,
        });
    }
    Ok(())
}

/// A namespace is one path segment.
fn check_name(name: &str) -> Result<()> {
    let bad = name.is_empty()
        || name == "."
        || name == ".."
        || name.contains('/')
        || name.contains('\\')
        || name.contains('\'')
        || name.starts_with(' ')
        || name.ends_with(' ');
    if bad {
        return Err(DuckdbError::BadName {
            which: Name::NamespaceName,
            value: name.to_string(),
            why: Refusal::NotAPathSegment,
        });
    }
    Ok(())
}

/// Pull `<namespace>/<kind>` out of a globbed path, ignoring anything that did
/// not come from under `base` and the definition file, which is not a kind.
fn split_namespace_kind(base: &str, path: &str) -> Option<(String, String)> {
    let rest = path.strip_prefix(base)?.trim_start_matches('/');
    let mut parts = rest.split('/');
    let name = parts.next()?;
    let kind = parts.next()?;
    if name.is_empty() || kind.is_empty() || kind == NS_FILE {
        return None;
    }
    Some((name.to_string(), kind.to_string()))
}

/// The namespace a path defines: `<base>/<namespace>/ns.toml` and nothing
/// deeper or shallower.
fn definition_of(base: &str, path: &str) -> Option<String> {
    let rest = path.strip_prefix(base)?.trim_start_matches('/');
    let (name, file) = rest.split_once('/')?;
    if name.is_empty() || file != NS_FILE {
        return None;
    }
    Some(name.to_string())
}

#[cfg(test)]
mod tests {
    use super::*;

    /// 「[Opus 5.5] A node's default, as one made now names it (ADR-026).」
    const DEFAULT: &str = "default-t";

    fn defined() -> Definition {
        Definition {
            owner: "google:104729".to_string(),
            enabled: true,
            created_at: "2026-08-17T09:00:00Z".to_string(),
            record: Record::None,
        }
    }

    fn park() -> (tempfile::TempDir, NamespaceStore) {
        let dir = tempfile::tempdir().expect("tempdir");
        let store = NamespaceStore::open(format!("file://{}", dir.path().display()), DEFAULT)
            .expect("open");
        (dir, store)
    }

    mod tim {
        use super::*;

        // An empty park has no namespaces, and saying so is not an error.
        #[test]
        fn a_fresh_location_holds_none() {
            let (_dir, store) = park();
            assert_eq!(store.list().expect("list"), Vec::new());
        }

        // A location that cannot be read is a different answer from one holding
        // nothing, and an empty list would say the second.
        #[test]
        fn an_unreadable_location_is_an_error_not_an_empty_park() {
            let store = NamespaceStore::open("s3://qntx-no-such-park-here/attestations", DEFAULT)
                .expect("open");
            assert!(store.list().is_err());
        }

        // Creating writes the file that defines it.
        #[test]
        fn creating_makes_it_listable() {
            let (_dir, store) = park();
            store.create("playground", &defined()).expect("create");

            let found = store.list().expect("list");
            assert_eq!(found.len(), 1);
            assert_eq!(found[0].name, "playground");
            assert_eq!(found[0].definition, Some(defined()));
        }

        // The file is the namespace, so it is a file somebody can open and read.
        #[test]
        fn what_gets_written_is_the_file() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");

            let wrote = std::fs::read_to_string(dir.path().join("pond/ns.toml")).expect("read");
            assert_eq!(
                wrote,
                "owner = \"google:104729\"\nenabled = true\ncreated_at = \"2026-08-17T09:00:00Z\"\n\n[record]\nkind = \"none\"\n"
            );
        }
    }

    mod record {
        use super::*;

        fn written(dir: &tempfile::TempDir, name: &str, body: &str) {
            std::fs::create_dir_all(dir.path().join(name)).expect("mkdir");
            std::fs::write(dir.path().join(name).join("ns.toml"), body).expect("write");
        }

        // "begin life dbless": a file written before namespaces had storage
        // says nothing of it, and that is none, not parquet.
        #[test]
        fn a_file_that_says_nothing_of_its_record_has_none() {
            let (dir, store) = park();
            written(
                &dir,
                "pond",
                "owner = \"google:104729\"\nenabled = true\ncreated_at = \"2026-08-17T09:00:00Z\"\n",
            );
            let found = store
                .definition("pond")
                .expect("definition")
                .expect("defined");
            assert_eq!(found.record, Record::None);
        }

        #[test]
        fn storage_is_given_once_from_none() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");
            store.set_record("pond", Record::Parquet).expect("give");
            assert_eq!(
                store
                    .definition("pond")
                    .expect("definition")
                    .expect("defined")
                    .record,
                Record::Parquet
            );
            assert!(store.set_record("pond", Record::Sqlite).is_err());
        }

        #[test]
        fn postgres_names_its_url_and_reads_back() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            let record = Record::Postgres {
                url: "ssm:///q/pond/postgres-url".to_string(),
            };
            store.set_record("pond", record.clone()).expect("give");

            let wrote = std::fs::read_to_string(dir.path().join("pond/ns.toml")).expect("read");
            assert!(wrote.ends_with(
                "[record]\nkind = \"postgres\"\nurl = \"ssm:///q/pond/postgres-url\"\n"
            ));
            let found = store
                .definition("pond")
                .expect("definition")
                .expect("defined");
            assert_eq!(found.record, record);
        }

        #[test]
        fn azure_sql_names_its_database_and_reads_back() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            let record = Record::AzureSql {
                url: "qntx.database.windows.net/pond".to_string(),
            };
            store.set_record("pond", record.clone()).expect("give");

            let wrote = std::fs::read_to_string(dir.path().join("pond/ns.toml")).expect("read");
            assert!(wrote.ends_with(
                "[record]\nkind = \"azuresql\"\nurl = \"qntx.database.windows.net/pond\"\n"
            ));
            let found = store
                .definition("pond")
                .expect("definition")
                .expect("defined");
            assert_eq!(found.record, record);
            let json = serde_json::to_string(&record).expect("json");
            assert_eq!(
                json,
                r#"{"kind":"azuresql","url":"qntx.database.windows.net/pond"}"#
            );
        }

        #[test]
        fn firestore_names_its_project_and_reads_back() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            let record = Record::Firestore {
                project: "pond-506807".to_string(),
            };
            store.set_record("pond", record.clone()).expect("give");

            let wrote = std::fs::read_to_string(dir.path().join("pond/ns.toml")).expect("read");
            assert!(wrote.ends_with("[record]\nkind = \"firestore\"\nproject = \"pond-506807\"\n"));
            let found = store
                .definition("pond")
                .expect("definition")
                .expect("defined");
            assert_eq!(found.record, record);
        }

        #[test]
        fn a_kind_nobody_named_is_refused() {
            let (dir, store) = park();
            written(
                &dir,
                "pond",
                "owner = \"o\"\nenabled = true\ncreated_at = \"t\"\n\n[record]\nkind = \"mysql\"\n",
            );
            assert!(store.definition("pond").is_err());
        }

        #[test]
        fn postgres_without_a_url_is_refused() {
            let (dir, store) = park();
            written(
                &dir,
                "pond",
                "owner = \"o\"\nenabled = true\ncreated_at = \"t\"\n\n[record]\nkind = \"postgres\"\n",
            );
            assert!(store.definition("pond").is_err());
        }

        #[test]
        fn a_namespace_nobody_defined_cannot_be_given_storage() {
            let (_dir, store) = park();
            assert!(store.set_record("pond", Record::Parquet).is_err());
        }
    }

    mod spike {
        use super::*;

        // One owner appears on many namespaces.
        #[test]
        fn one_owner_holds_many() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");
            store.create("playground", &defined()).expect("create");

            let names: Vec<String> = store
                .list()
                .expect("list")
                .into_iter()
                .map(|n| n.name)
                .collect();
            assert_eq!(names, vec!["playground", "pond"]);
        }

        #[test]
        fn a_name_that_is_taken_is_refused() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");

            assert!(store.create("pond", &defined()).is_err());
        }

        // A namespace is one path segment. A name that escapes it would put a
        // namespace somewhere the location does not reach.
        #[test]
        fn a_name_that_is_a_path_is_refused() {
            let (_dir, store) = park();
            assert!(store.create("pond/ducks", &defined()).is_err());
            assert!(store.create("..", &defined()).is_err());
            assert!(store.create("", &defined()).is_err());
        }

        // Written as it stands means a value carrying a quote would come back as
        // something else, so it does not get written at all.
        #[test]
        fn an_owner_that_would_not_read_back_is_refused() {
            let (_dir, store) = park();
            let sneaky = Definition {
                owner: "magpie\"\nenabled = false\nx = \"".to_string(),
                ..defined()
            };
            assert!(store.create("pond", &sneaky).is_err());
        }
    }

    mod jenny {
        use super::*;

        // Asking whether a namespace is defined is a lookup. Nothing there is an
        // answer, not a failure to get one.
        #[test]
        fn a_namespace_nobody_defined_answers_nothing() {
            let (_dir, store) = park();
            assert_eq!(store.definition("pond").expect("definition"), None);
        }

        // The namespaces that predate the file are still real, and hiding them
        // would make the list a record of this feature rather than of the disk.
        #[test]
        fn a_namespace_nobody_defined_still_lists() {
            let (dir, store) = park();
            let kind = dir.path().join("ducks/attestations");
            std::fs::create_dir_all(&kind).expect("mkdir");
            std::fs::write(kind.join("a.parquet"), b"x").expect("write");

            let found = store.list().expect("list");
            assert_eq!(found.len(), 1);
            assert_eq!(found[0].name, "ducks");
            assert_eq!(found[0].definition, None);
            assert_eq!(found[0].kinds, vec!["attestations"]);
        }

        // Reading a torn definition as nobody having defined it would let
        // create() take the name, and the attestations under it with it.
        #[test]
        fn an_unreadable_definition_does_not_free_the_name() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            let file = dir.path().join("pond/ns.toml");
            std::fs::write(&file, b"this is not toml").expect("corrupt");

            assert!(store.definition("pond").is_err());

            let thief = Definition {
                owner: "google:magpie".to_string(),
                ..defined()
            };
            assert!(store.create("pond", &thief).is_err());

            let left = std::fs::read_to_string(&file).expect("read");
            assert!(!left.contains("magpie"), "the file was overwritten: {left}");
        }

        // Asking whether a name is free reads the files that are there, and one
        // of them being torn is that namespace's problem and not this name's.
        #[test]
        fn a_torn_neighbour_does_not_refuse_a_new_name() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            std::fs::write(dir.path().join("pond/ns.toml"), b"this is not toml").expect("corrupt");

            assert_eq!(store.definition("playground").expect("definition"), None);
            store.create("playground", &defined()).expect("create");
        }

        // 「[Opus 5.6] One namespace of a kind this build does not know kept every other」
        // 「[Opus 5.6] one from being opened.」
        #[test]
        fn a_neighbour_of_a_kind_nobody_knows_is_listed_beside_the_others() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            store.create("lake", &defined()).expect("create");
            std::fs::write(
                dir.path().join("lake/ns.toml"),
                b"owner = \"google:104729\"\nenabled = true\ncreated_at = \"2026-08-17T09:00:00Z\"\n\n[record]\nkind = \"clay\"\n",
            )
            .expect("write");

            let found = store.list().expect("list");
            assert_eq!(found.len(), 2);
            assert_eq!((&found[0].name[..], &found[0].definition), ("lake", &None));
            let why = found[0].unread.as_deref().expect("why it did not read");
            assert!(why.contains("lake/ns.toml"), "{why}");
            assert!(why.contains("clay"), "{why}");
            assert_eq!(found[1].definition, Some(defined()));
            assert_eq!(found[1].unread, None);
        }

        // 「[Opus 5.6] A file that is there and cannot be fetched closes its own namespace too.」
        #[cfg(unix)]
        #[test]
        fn a_neighbour_whose_file_cannot_be_fetched_is_listed_beside_the_others() {
            use std::os::unix::fs::PermissionsExt;

            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            store.create("lake", &defined()).expect("create");
            let shut = std::fs::Permissions::from_mode(0o000);
            std::fs::set_permissions(dir.path().join("lake/ns.toml"), shut).expect("shut");

            let found = store.list().expect("list");
            assert_eq!(found.len(), 2);
            assert_eq!((&found[0].name[..], &found[0].definition), ("lake", &None));
            let why = found[0].unread.as_deref().expect("why it was not fetched");
            assert!(why.contains("lake/ns.toml"), "{why}");
            assert_eq!(found[1].definition, Some(defined()));
            assert_eq!(found[1].unread, None);
        }

        // A file that does not say whether the namespace is enabled has not
        // defined it. Guessing enabled would put it into service.
        #[test]
        fn a_definition_that_says_nothing_about_enabled_is_not_one() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            std::fs::write(
                dir.path().join("pond/ns.toml"),
                b"owner = \"google:104729\"\ncreated_at = \"2026-08-17T09:00:00Z\"\n",
            )
            .expect("write");

            assert!(store.definition("pond").is_err());
        }

        // Disabled is a state the file carries, so it reads back as one.
        #[test]
        fn a_disabled_namespace_says_so() {
            let (_dir, store) = park();
            let off = Definition {
                enabled: false,
                ..defined()
            };
            store.create("pond", &off).expect("create");

            assert_eq!(store.definition("pond").expect("definition"), Some(off));
        }

        // What a namespace holds is what it is made of, so the kinds come back
        // deduplicated rather than once per object under them.
        #[test]
        fn the_kinds_are_what_it_holds() {
            let (dir, store) = park();
            let root = dir.path().join("playground");
            std::fs::create_dir_all(root.join("attestations")).expect("mkdir");
            std::fs::create_dir_all(root.join("watchers")).expect("mkdir");
            std::fs::write(root.join("attestations/a.parquet"), b"x").expect("write");
            std::fs::write(root.join("attestations/b.parquet"), b"x").expect("write");
            std::fs::write(root.join("watchers/w.parquet"), b"x").expect("write");

            let found = store.list().expect("list");
            assert_eq!(found[0].kinds, vec!["attestations", "watchers"]);
        }

        // The file defines the namespace; it is not one of the things it holds.
        #[test]
        fn the_file_is_not_a_kind() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");

            let found = store.list().expect("list");
            assert_eq!(found[0].kinds, Vec::<String>::new());
        }
    }

    mod marcus {
        use super::*;

        /// One attestation file under a namespace, named as a flush names them.
        fn flushed(dir: &tempfile::TempDir, namespace: &str, leaf: &str, body: &[u8]) {
            let kind = dir.path().join(namespace).join("attestations");
            std::fs::create_dir_all(&kind).expect("mkdir");
            std::fs::write(kind.join(leaf), body).expect("write");
        }

        /// What a namespace's attestations prefix holds, by name.
        fn held(dir: &tempfile::TempDir, namespace: &str) -> Vec<String> {
            let kind = dir.path().join(namespace).join("attestations");
            let Ok(entries) = std::fs::read_dir(&kind) else {
                return Vec::new();
            };
            let mut names: Vec<String> = entries
                .map(|e| e.expect("entry").file_name().to_string_lossy().into_owned())
                .collect();
            names.sort();
            names
        }

        // Turning a namespace off says nothing about whose it is.
        #[test]
        fn disabling_keeps_the_owner_and_the_date() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");

            store.set_enabled("pond", false).expect("disable");

            let after = store.definition("pond").expect("definition").expect("some");
            assert!(!after.enabled);
            assert_eq!(after.owner, defined().owner);
            assert_eq!(after.created_at, defined().created_at);
        }

        // Re-enabling opens the same bytes again (ADR-027).
        #[test]
        fn enabling_again_restores_what_was_there() {
            let (_dir, store) = park();
            store.create("pond", &defined()).expect("create");

            store.set_enabled("pond", false).expect("disable");
            store.set_enabled("pond", true).expect("enable");

            assert_eq!(
                store.definition("pond").expect("definition"),
                Some(defined())
            );
        }

        // Disabled refuses reads, and system holds the users and the roles, so
        // a disabled system cannot read the SUPER who would turn it back on.
        #[test]
        fn the_node_cannot_be_switched_off() {
            let (_dir, store) = park();
            for name in [namespace::SYSTEM, DEFAULT] {
                store.create(name, &defined()).expect("create");
                assert!(store.set_enabled(name, false).is_err(), "{name} went off");
                let after = store.definition(name).expect("definition").expect("some");
                assert!(after.enabled, "{name} was written anyway");
            }
        }

        // Writing one here would define a namespace by disabling it.
        #[test]
        fn a_namespace_nobody_defined_cannot_be_turned_off() {
            let (_dir, store) = park();
            assert!(store.set_enabled("pond", false).is_err());
            assert_eq!(store.definition("pond").expect("definition"), None);
        }

        // The rows are not rewritten, so what lands is what left.
        #[test]
        fn draining_carries_the_files_whole() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            flushed(&dir, "pond", "1-a.parquet", b"first");
            flushed(&dir, "pond", "2-b.parquet", b"second");

            assert_eq!(store.drain("pond", DEFAULT).expect("drain"), 2);

            assert_eq!(held(&dir, "pond"), Vec::<String>::new());
            assert_eq!(held(&dir, DEFAULT), vec!["1-a.parquet", "2-b.parquet"]);
            let landed = dir
                .path()
                .join(format!("{DEFAULT}/attestations/1-a.parquet"));
            assert_eq!(std::fs::read(landed).expect("read"), b"first");
        }

        // A watcher carried elsewhere would fire on what it was never about.
        #[test]
        fn draining_leaves_the_standing_instructions() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            let watchers = dir.path().join("pond/watchers");
            std::fs::create_dir_all(&watchers).expect("mkdir");
            std::fs::write(watchers.join("ax-1.json"), b"{}").expect("write");

            store.drain("pond", DEFAULT).expect("drain");

            assert!(watchers.join("ax-1.json").exists());
            assert!(!dir.path().join(format!("{DEFAULT}/watchers")).exists());
        }

        // Turning it off is reversible and comes first.
        #[test]
        fn a_namespace_still_in_service_is_not_deleted() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            flushed(&dir, "pond", "1-a.parquet", b"first");

            assert!(store.delete("pond").is_err());
            assert!(store.definition("pond").expect("definition").is_some());
            assert_eq!(held(&dir, "pond"), vec!["1-a.parquet"]);
        }

        // Deleting ends the namespace, not what it held.
        #[test]
        fn deleting_drains_first() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            flushed(&dir, "pond", "1-a.parquet", b"first");
            store.set_enabled("pond", false).expect("disable");

            store.delete("pond").expect("delete");

            assert_eq!(store.definition("pond").expect("definition"), None);
            assert_eq!(held(&dir, DEFAULT), vec!["1-a.parquet"]);
            assert!(!store.list().expect("list").iter().any(|n| n.name == "pond"));
        }

        // Nuking empties default and leaves it standing, so a caller who names
        // no namespace still arrives somewhere.
        #[test]
        fn nuking_empties_default_and_leaves_it_there() {
            let (dir, store) = park();
            store.create(DEFAULT, &defined()).expect("create");
            flushed(&dir, DEFAULT, "1-a.parquet", b"first");
            flushed(&dir, DEFAULT, "2-b.parquet", b"second");

            assert_eq!(store.nuke().expect("nuke"), 2);

            assert_eq!(held(&dir, DEFAULT), Vec::<String>::new());
            assert_eq!(
                store.definition(DEFAULT).expect("definition"),
                Some(defined()),
                "default stopped being defined by being emptied"
            );
        }

        // It is the only one. Everything drains here, so emptying anything else
        // would be a delete that kept the name.
        #[test]
        fn nuking_reaches_no_other_namespace() {
            let (dir, store) = park();
            store.create("pond", &defined()).expect("create");
            flushed(&dir, "pond", "1-a.parquet", b"first");
            flushed(&dir, DEFAULT, "2-b.parquet", b"second");

            store.nuke().expect("nuke");

            assert_eq!(held(&dir, "pond"), vec!["1-a.parquet"]);
            assert_eq!(held(&dir, DEFAULT), Vec::<String>::new());
        }

        // One is the node, the other is where a caller who names none acts.
        #[test]
        fn the_two_the_node_keeps_cannot_be_deleted() {
            let (_dir, store) = park();
            for name in [namespace::SYSTEM, DEFAULT] {
                store.create(name, &defined()).expect("create");
                assert!(store.delete(name).is_err(), "{name} was deleted");
                assert!(store.definition(name).expect("definition").is_some());
            }
        }
    }
}
