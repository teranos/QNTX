package parity

import (
	"context"
	"embed"
	"io"
	"io/fs"
	"path"
	"strings"

	"github.com/bufbuild/protocompile"
	"github.com/teranos/QNTX/internal/governance"
	"github.com/teranos/QNTX/plugin/grpc/protocol"
	"github.com/teranos/QNTX/server/sigil"
	"google.golang.org/genproto/googleapis/api/annotations"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/reflect/protoreflect"
	"google.golang.org/protobuf/reflect/protoregistry"
	"google.golang.org/protobuf/types/descriptorpb"
)

// The references a signum can be held to, each pinned in a directory named for
// the reference, its version and the commit it was taken at, with SOURCE
// saying where it came from: umami is umami_v3.3.1_ca661c7, a2a is
// held by a2a-go (sdk.go), mcp is mcp_2026-07-28_5f5440b, github is
// github_2026-03-10_7bdf5f0, oasf is oasf_v1.1.3_243e9dd. A reference is read
// as it is: a schema.prisma as Prisma, a .proto as the descriptors it compiles
// to, a schema.json as JSON Schema, a .d.ts as the TypeScript types it
// declares, an openapi.json as the operations and schemas of an OpenAPI
// description. A .proto that imports by its path is pinned at that path:
// oasf's are under agntcy/, its taxonomies under schema/, and the JSON Schema
// 「[Fable 5.1] its server gives a Record is record.schema.json. TEI's ODD is pinned under」
// 「[Fable 5.1] Specs/ as the Guidelines keep it: tei is tei_4.12.0_113e933 (odd.go).」
// 「[Fable 5.1] OTLP's .proto files are under opentelemetry/, the path they import each」
// 「[Fable 5.1] other by: otlp is otlp_v1.11.0_790608c, the commit go.mod's」
// 「[Fable 5.1] go.opentelemetry.io/proto/otlp v1.11.0 is generated from.」
// 「[Fable 5.2] Agent Skills names no version, so its version is the day of the commit:」
// 「[Fable 5.2] agentskills is agentskills_2026-08-04_217be54, its specification.mdx read as」
// 「[Fable 5.2] the fields of a SKILL.md (agentskills.go).」
//
//go:embed */schema.prisma */schema.json */openapi.words.json */words */*.d.ts */openapi.json */agntcy */schema */record.schema.json */Specs */opentelemetry */specification.mdx
var pinned embed.FS

// Reference is the schema of the reference named: from the SDK that holds it,
// or the one directory pinned for it.
func Reference(name string) (Schema, *protocol.Refusal) {
	if files, held := fromSDK[name]; held {
		return sdkReference(files)
	}
	dir, files, refused := pinnedAt(name)
	if refused != nil {
		return Schema{}, refused
	}
	var protos, declarations, specs []string
	prisma, jsonSchema, openAPI, specification := false, false, false, false
	for _, name := range files {
		switch {
		case name == "specification.mdx":
			specification = true
		case strings.HasPrefix(name, "Specs/") && strings.HasSuffix(name, ".xml"):
			specs = append(specs, name)
		case name == "schema.prisma":
			prisma = true
		case name == "schema.json":
			jsonSchema = true
		case name == "openapi.json":
			openAPI = true
		case strings.HasSuffix(name, ".d.ts"):
			declarations = append(declarations, name)
		case strings.HasSuffix(name, ".proto"):
			protos = append(protos, name)
		}
	}
	switch {
	case prisma:
		// A record and the types of what is sent to it are one reference:
		// Umami's schema.prisma and its tracker's index.d.ts.
		schema, refused := prismaAt(dir, "schema.prisma")
		if refused != nil {
			return Schema{}, refused
		}
		return withDeclarations(schema, dir, declarations)
	case jsonSchema:
		return jsonSchemaAt(path.Join(dir, "schema.json"))
	case openAPI:
		return openAPIAt(path.Join(dir, "openapi.json"))
	case len(declarations) > 0:
		return withDeclarations(Schema{fits: tsFits}, dir, declarations)
	case len(specs) > 0:
		return oddAt(dir, specs)
	case specification:
		return agentSkillsAt(dir, "specification.mdx")
	}
	if len(protos) == 0 {
		return Schema{}, failed("%s holds no schema.prisma, no .proto, no schema.json, no .d.ts, no openapi.json, no Specs/ and no specification.mdx", dir)
	}
	return protoAt(dir, protos)
}

// Descriptors is the .proto files pinned for the reference named, as they
// compile, for whatever reads more of a reference than its messages.
func Descriptors(name string) ([]protoreflect.FileDescriptor, *protocol.Refusal) {
	if files, held := fromSDK[name]; held {
		return files, nil
	}
	dir, files, refused := pinnedAt(name)
	if refused != nil {
		return nil, refused
	}
	var protos []string
	for _, file := range files {
		if strings.HasSuffix(file, ".proto") {
			protos = append(protos, file)
		}
	}
	if len(protos) == 0 {
		return nil, failed("%s holds no .proto", dir)
	}
	return compileAt(dir, protos)
}

// Says is what each message, field, service and method of the .proto files pinned for
// the reference named says of itself, by full name, in the reference's own
// comments. One that says nothing is left out.
func Says(name string) (map[string]string, *protocol.Refusal) {
	files, refused := Descriptors(name)
	if refused != nil {
		return nil, refused
	}
	says := map[string]string{}
	// An SDK says more than its messages: what its client does, as make says
	// read it.
	if _, held := fromSDK[name]; held {
		for said, words := range sdkSaid() {
			says[said] = words
		}
	}
	keep := func(d protoreflect.Descriptor) {
		if said := saysOf(d); said != "" {
			says[string(d.FullName())] = said
		}
	}
	var messagesSay func(protoreflect.MessageDescriptors)
	messagesSay = func(messages protoreflect.MessageDescriptors) {
		for i := 0; i < messages.Len(); i++ {
			message := messages.Get(i)
			keep(message)
			for j := 0; j < message.Fields().Len(); j++ {
				keep(message.Fields().Get(j))
			}
			messagesSay(message.Messages())
		}
	}
	for _, file := range files {
		messagesSay(file.Messages())
		for i := 0; i < file.Services().Len(); i++ {
			keep(file.Services().Get(i))
			methods := file.Services().Get(i).Methods()
			for j := 0; j < methods.Len(); j++ {
				keep(methods.Get(j))
			}
		}
	}
	return says, nil
}

// pinnedAt is the one directory pinned for the reference named, and its files.
func pinnedAt(name string) (string, []string, *protocol.Refusal) {
	entries, err := fs.ReadDir(pinned, ".")
	if err != nil {
		return "", nil, failed("the pinned references did not read: %v", err)
	}
	var found, held []string
	for reference := range fromSDK {
		held = append(held, reference)
	}
	for _, entry := range entries {
		reference, _, _ := strings.Cut(entry.Name(), "_")
		held = append(held, reference)
		if reference == name {
			found = append(found, entry.Name())
		}
	}
	switch len(found) {
	case 0:
		return "", nil, &protocol.Refusal{Why: sigil.NotFound, Param: "reference",
			Says: governance.Say("the-node-holds-no-schema-for-it", "name", name, "held", strings.Join(held, ", "))}
	case 1:
	default:
		return "", nil, failed("%s is pinned more than once: %s", name, strings.Join(found, ", "))
	}
	// A file is named by its path in the directory, which for a .proto is the
	// path it is imported by.
	var files []string
	err = fs.WalkDir(pinned, found[0], func(at string, entry fs.DirEntry, err error) error {
		if err != nil || entry.IsDir() {
			return err
		}
		files = append(files, strings.TrimPrefix(at, found[0]+"/"))
		return nil
	})
	if err != nil {
		return "", nil, failed("%s did not read: %v", found[0], err)
	}
	return found[0], files, nil
}

func prismaAt(dir, file string) (Schema, *protocol.Refusal) {
	schema := path.Join(dir, file)
	raw, err := pinned.ReadFile(schema)
	if err != nil {
		return Schema{}, failed("%s did not read: %v", schema, err)
	}
	models, err := ParsePrisma(schema, raw)
	if err != nil {
		return Schema{}, failed("%v", err)
	}
	if err := wordsFromAPI(dir, models); err != nil {
		return Schema{}, failed("%v", err)
	}
	return Prisma(models), nil
}

// withDeclarations is a schema with the models of the .d.ts files beside it,
// each column held to TypeScript's types and saying it was read there.
func withDeclarations(schema Schema, dir string, files []string) (Schema, *protocol.Refusal) {
	for _, file := range files {
		declarations := path.Join(dir, file)
		raw, err := pinned.ReadFile(declarations)
		if err != nil {
			return Schema{}, failed("%s did not read: %v", declarations, err)
		}
		models, err := ParseTypeScript(declarations, raw)
		if err != nil {
			return Schema{}, failed("%v", err)
		}
		for i := range models {
			m := &models[i]
			if m.Says != "" {
				m.SaysFrom = file + " · " + m.Name
			}
			for j := range m.Columns {
				c := &m.Columns[j]
				c.fits = tsFits
				if c.Says != "" {
					c.SaysFrom = file + " · " + m.Name + "." + c.Name
				}
			}
		}
		schema.Models = append(schema.Models, models...)
	}
	return schema, nil
}

func jsonSchemaAt(schema string) (Schema, *protocol.Refusal) {
	raw, err := pinned.ReadFile(schema)
	if err != nil {
		return Schema{}, failed("%s did not read: %v", schema, err)
	}
	read, err := ParseJSONSchema(schema, raw)
	if err != nil {
		return Schema{}, failed("%v", err)
	}
	return read, nil
}

func openAPIAt(description string) (Schema, *protocol.Refusal) {
	raw, err := pinned.ReadFile(description)
	if err != nil {
		return Schema{}, failed("%s did not read: %v", description, err)
	}
	read, err := ParseOpenAPI(description, raw)
	if err != nil {
		return Schema{}, failed("%v", err)
	}
	return read, nil
}

// protoAt is the messages of the .proto files of dir as a reference.
func protoAt(dir string, names []string) (Schema, *protocol.Refusal) {
	files, refused := compileAt(dir, names)
	if refused != nil {
		return Schema{}, refused
	}
	var models []Model
	for _, file := range files {
		models = append(models, messagesOf(file.Package(), file.Messages())...)
	}
	return Schema{Models: models, fits: func(kind protoreflect.Kind, column Column) bool {
		return column.Type == kind.String()
	}}, nil
}

// compileAt compiles the .proto files of dir. What they import from google/api
// is what this binary links of genproto; google/protobuf is protocompile's own.
func compileAt(dir string, names []string) ([]protoreflect.FileDescriptor, *protocol.Refusal) {
	compiler := protocompile.Compiler{
		// The comments are what the spec says of its own messages and fields.
		SourceInfoMode: protocompile.SourceInfoStandard,
		Resolver: protocompile.WithStandardImports(protocompile.CompositeResolver{
			&protocompile.SourceResolver{Accessor: func(name string) (io.ReadCloser, error) {
				return pinned.Open(path.Join(dir, name))
			}},
			protocompile.ResolverFunc(func(name string) (protocompile.SearchResult, error) {
				file, err := protoregistry.GlobalFiles.FindFileByPath(name)
				if err != nil {
					return protocompile.SearchResult{}, err
				}
				return protocompile.SearchResult{Desc: file}, nil
			}),
		}),
	}
	files, err := compiler.Compile(context.Background(), names...)
	if err != nil {
		return nil, failed("%s did not compile: %v", dir, err)
	}
	compiled := make([]protoreflect.FileDescriptor, 0, len(files))
	for _, file := range files {
		compiled = append(compiled, file)
	}
	return compiled, nil
}

// messagesOf is every message, nested ones after their parent, each named
// without its package: AgentSkill, not lf.a2a.v1.AgentSkill.
func messagesOf(pkg protoreflect.FullName, messages protoreflect.MessageDescriptors) []Model {
	var models []Model
	for i := 0; i < messages.Len(); i++ {
		message := messages.Get(i)
		if message.IsMapEntry() {
			continue
		}
		model := Model{Name: strings.TrimPrefix(string(message.FullName()), string(pkg)+"."), Says: saysOf(message)}
		fields := message.Fields()
		for j := 0; j < fields.Len(); j++ {
			field := fields.Get(j)
			kind := field.Kind().String()
			if field.IsMap() {
				kind = "map"
			}
			model.Columns = append(model.Columns, Column{
				Name: string(field.Name()), Type: kind, List: field.IsList(), Required: Required(field), Says: saysOf(field),
			})
		}
		models = append(models, model)
		models = append(models, messagesOf(pkg, message.Messages())...)
	}
	return models
}

// Required reads google.api.field_behavior off a field: whether the reference
// says a value must be there. The compiled options carry the extension as
// bytes, so they are read again against the registry this binary links, where
// field_behavior is known.
func Required(field protoreflect.FieldDescriptor) bool {
	raw, err := proto.Marshal(field.Options())
	if err != nil {
		return false
	}
	options := &descriptorpb.FieldOptions{}
	if err := proto.Unmarshal(raw, options); err != nil {
		return false
	}
	behaviors, ok := proto.GetExtension(options, annotations.E_FieldBehavior).([]annotations.FieldBehavior)
	if !ok {
		return false
	}
	for _, behavior := range behaviors {
		if behavior == annotations.FieldBehavior_REQUIRED {
			return true
		}
	}
	return false
}
