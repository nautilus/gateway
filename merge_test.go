package gateway

import (
	"bytes"
	"iter"
	"slices"
	"strings"
	"testing"

	"github.com/nautilus/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
	"github.com/vektah/gqlparser/v2/formatter"
)

func TestMergeSchema_assignQueryType(t *testing.T) {
	t.Parallel()
	// create the first schema
	schema1, err := graphql.LoadSchema(`
			type Query {
				firstName: String!
			}
	`)

	// make sure nothing went wrong
	assert.Nil(t, err)

	// and the second schema we are going to make
	schema2, err := graphql.LoadSchema(`
			type Query {
				lastName: String!
			}
	`)
	// make sure nothing went wrong
	assert.Nil(t, err)

	// merge the schemas together
	schema, err := New([]*graphql.RemoteSchema{
		{Schema: schema1, URL: "url1"},
		{Schema: schema2, URL: "url2"},
	})
	// make sure nothing went wrong
	assert.Nil(t, err)

	// look up the definition for the User type
	definition := schema.schema.Query
	if definition == nil {
		t.Error("Could not find a query type")
	}
}

func TestMergeSchema_assignMutationType(t *testing.T) {
	t.Parallel()
	// create the first schema
	schema1, err := graphql.LoadSchema(`
			type Mutation {
				firstName: String!
			}
	`)

	// make sure nothing went wrong
	assert.Nil(t, err)

	// and the second schema we are going to make
	schema2, err := graphql.LoadSchema(`
			type Mutation {
				lastName: String!
			}
	`)
	// make sure nothing went wrong
	assert.Nil(t, err)

	// merge the schemas together
	schema, err := New([]*graphql.RemoteSchema{
		{Schema: schema1, URL: "url1"},
		{Schema: schema2, URL: "url2"},
	})
	// make sure nothing went wrong
	assert.Nil(t, err)

	// look up the definition for the User type
	definition := schema.schema.Mutation
	if definition == nil {
		t.Error("Could not find a Mutation type")
	}
}

func TestMergeSchema_inputObjects(t *testing.T) {
	t.Parallel()
	t.Run("Matching fields", func(t *testing.T) {
		t.Parallel()
		// merge the schema with one that should work
		originalSchema, err := graphql.LoadSchema(`
			input Foo {
				firstName: String!
			}
		`)
		assert.Nil(t, err)
		schema, err := testMergeSchemas(t, originalSchema, `
			input Foo {
				firstName: String!
			}
		`)
		if err != nil {
			t.Error(err.Error())
		}

		// look up the Foo input type
		inputType := schema.Types["Foo"]

		if !assert.NotNil(t, inputType, "Could not find input type Foo") {
			return
		}

		if len(inputType.Fields) != 1 {
			t.Errorf("Encountered incorrect number of fields. Expected 1 found %v", len(inputType.Fields))
			return
		}
	})

	t.Run("Mismatched directive lists", func(t *testing.T) {
		t.Parallel()
		originalSchema, err := graphql.LoadSchema(`
			input Foo {
				firstName: String!
			}
		`)
		require.NoError(t, err)
		schema, err := testMergeSchemas(t, originalSchema, `
			directive @bar on INPUT_OBJECT
			input Foo @bar {
				firstName: String!
			}
		`)
		require.NoError(t, err)
		var schemaBuffer bytes.Buffer
		formatter.NewFormatter(&schemaBuffer).FormatSchema(schema)
		assert.Contains(t, schemaBuffer.String(), strings.TrimSpace(`
directive @bar on INPUT_OBJECT
input Foo @bar {
	firstName: String!
}
		`))
	})

	// the table we are testing
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Conflicting Fields",
			`
				input Foo {
					firstName: String!
				}
			`,
			`
				input Foo {
					lastName: String!
				}
			`,
		},
		{
			"Different Fields",
			`
				input Foo {
					firstName: String!
					lastName: String!
				}
			`,
			`
				input Foo {
					lastName: String!
				}
			`,
		},
		{
			"Conflicting directives",
			`
				directive @foo on INPUT_OBJECT

				input Foo @foo {
					lastName: String!
				}
			`,
			`
				directive @bar on INPUT_OBJECT

				input Foo @bar {
					lastName: String!
				}
			`,
		},
		{
			"Conflicting field directives",
			`
				directive @foo on INPUT_FIELD_DEFINITION

				input Foo {
					lastName: String! @foo
				}
			`,
			`
				directive @bar on INPUT_FIELD_DEFINITION

				input Foo  {
					lastName: String! @bar
				}
			`,
		},
		{
			"Conflicting total field directives",
			`
				directive @foo on INPUT_FIELD_DEFINITION

				directive @bar on INPUT_FIELD_DEFINITION

				input Foo {
					lastName: String! @foo @bar
				}
			`,
			`
				directive @foo on INPUT_FIELD_DEFINITION

				input Foo  {
					lastName: String! @foo
				}
			`,
		},
	})
}

func TestMergeSchema_objectTypes(t *testing.T) {
	t.Parallel()
	t.Run("Merge fields", func(t *testing.T) {
		t.Parallel()
		// create the first schema
		originalSchema, err := graphql.LoadSchema(`
			type User {
				firstName: String!
			}
		`)
		assert.Nil(t, err)

		// merge the schema with one that should work
		schema, err := testMergeSchemas(t, originalSchema, `
				type User {
					lastName: String!
				}
		`)
		if err != nil {
			t.Error(err.Error())
			return
		}

		// look up the definition for the User type
		definition, exists := schema.Types["User"]
		// make sure the definition exists
		assert.True(t, exists)

		assert.Len(t, definition.Fields, 2)

		// it should have 2 fields: firstName and lastName
		var firstNameDefinition *ast.FieldDefinition
		var lastNameDefinition *ast.FieldDefinition

		// look for the definitions
		for _, field := range definition.Fields {
			switch field.Name {
			case "firstName":
				firstNameDefinition = field
			case "lastName":
				lastNameDefinition = field
			}
		}

		// make sure the firstName definition exists
		if firstNameDefinition == nil {
			t.Error("could not find definition for first name")
			return
		}
		assert.Equal(t, "String!", firstNameDefinition.Type.String())

		// make sure the lastName definition exists
		if lastNameDefinition == nil {
			t.Error("could not find definition for last name")
			return
		}
		assert.Equal(t, "String!", lastNameDefinition.Type.String())
	})

	// the table we are testing
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Conflicting Field Type",
			`
				type User {
					firstName: String
				}
			`,
			`
				type User {
					firstName: Int
				}
			`,
		},
		{
			"Conflicting declaration directives",
			`
				directive @foo on OBJECT

				type User @foo {
					firstName: String
				}
			`,
			`
				directive @bar on OBJECT

				type User @bar {
					firstName: String
				}
			`,
		},
		{
			"Conflicting field directives",
			`
				directive @foo(url: String!) on FIELD_DEFINITION

				type User {
					firstName: String! @foo(url: "3")
				}
			`,
			`
				directive @foo(url: String!) on FIELD_DEFINITION

				type User {
					firstName: String! @foo(url: "2")
				}
			`,
		},
		{
			"Conflicting field argument default value",
			`
				type User {
					firstName(arg: String = "abc"): String!
				}
			`,
			`
				type User {
					firstName(arg: String = "def"): String!
				}
			`,
		},
		{
			"Conflicting number of directive arguments",
			`
				directive @foo(url: String!, url2: String) on FIELD_DEFINITION

				type User {
					firstName: String! @foo(url: "3")
				}
			`,
			`
				directive @foo(url: String!, url2: String) on FIELD_DEFINITION

				type User {
					firstName: String! @foo(url: "3", url2: "3")
				}
			`,
		},
		{
			"Conflicting name of multiple arguments",
			`
				type User {
					firstName(url: String, url2: String): String!
				}
			`,
			`
				type User {
					firstName(url: String, url3: String): String!
				}
			`,
		},
		{
			"Conflicting field types",
			`
				type User {
					firstName: [String]
				}
			`,
			`
				type User {
					firstName: String
				}
			`,
		},
		{
			"Conflicting inner field types",
			`
				type User {
					firstName: [Int]
				}
			`,
			`
				type User {
					firstName: [String]
				}
			`,
		},
	})
}

func TestMergeSchema_enums(t *testing.T) {
	t.Parallel()
	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		// the directive that we are always comparing to
		originalSchema, err := graphql.LoadSchema(`
			enum Foo {
				Bar
				Baz
			}
		`)
		// make sure nothing went wrong
		if !assert.Nil(t, err, "original schema didn't parse") {
			return
		}

		// merge the schema with one that should work
		_, err = testMergeSchemas(t, originalSchema, `
			enum Foo {
				Bar
				Baz
			}
		`)
		if err != nil {
			t.Error(err.Error())
		}
	})

	// the table we are testing
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Conflicting Names",
			`
				enum Foo {
					Bar
					Baz
				}
			`,
			`
				enum Foo {
					Bar
				}
			`,
		},
	})
}

func TestMergeSchema_directiveDefinitions(t *testing.T) {
	t.Parallel()
	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		// the directive that we are always comparing to
		originalSchema, err := graphql.LoadSchema(`
			directive @foo(url: String = "url") on FIELD_DEFINITION
		`)
		// make sure nothing went wrong
		if !assert.Nil(t, err, "original schema didn't parse") {
			return
		}

		// merge the schema with one that should work
		_, err = testMergeSchemas(t, originalSchema, `
			directive @foo(url: String = "url") on FIELD_DEFINITION
		`)
		if err != nil {
			t.Error(err.Error())
		}
	})

	// run the table of tests
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Different Argument Type",
			`
				directive @foo(url: String) on FIELD_DEFINITION
			`,
			`
				directive @foo(url: String!) on FIELD_DEFINITION
			`,
		},
		{
			"Different Arguments",
			`
				directive @foo(url: String) on FIELD_DEFINITION
			`,
			`
				directive @foo(url: String, number: Int) on FIELD_DEFINITION
			`,
		},
		{
			"Different Location",
			`
				directive @foo on FIELD_DEFINITION
			`,
			`
				directive @foo on FRAGMENT_SPREAD
			`,
		},
		{
			"Different field types",
			`
				directive @foo(foo: String) on FIELD_DEFINITION
			`,
			`
				directive @foo(foo: [String]) on FIELD_DEFINITION
			`,
		},
		{
			"Different Number of Locations",
			`
				directive @foo on FIELD_DEFINITION
			`,
			`
				directive @foo on FRAGMENT_SPREAD | FIELD_DEFINITION
			`,
		},
		{
			"Different Default Value",
			`
				directive @foo(url: String = "url") on FIELD_DEFINITION
			`,
			`
				directive @foo(url: String = "not-url") on FIELD_DEFINITION
			`,
		},
	})
}

func TestMergeSchema_union(t *testing.T) {
	t.Parallel()
	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		// the directive that we are always comparing to
		originalSchema, err := graphql.LoadSchema(`
			type CatPhoto {
				species: String
			}

			type DogPhoto {
				species: String
			}

			union Photo = CatPhoto | DogPhoto
		`)
		// make sure nothing went wrong
		if !assert.Nil(t, err, "original schema didn't parse") {
			return
		}

		// merge the schema with one that should work
		schema, err := testMergeSchemas(t, originalSchema, `
			type CatPhoto {
				species: String
			}

			type DogPhoto {
				species: String
			}

			union Photo = CatPhoto | DogPhoto
		`)
		if err != nil {
			t.Error(err.Error())
		}

		schemaUnion := schema.Types["Photo"]

		previousTypes := Set{}
		for _, subType := range schemaUnion.Types {
			previousTypes.Add(subType)
		}

		assert.True(t, previousTypes["CatPhoto"])
		assert.True(t, previousTypes["DogPhoto"])
	})

	// the table we are testing
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Different Subtypes",
			`
				type CatPhoto {
					species: String
				}

				type DogPhoto {
					species: String
				}

				union Photo = CatPhoto | DogPhoto
			`,
			`
				type NotCatPhoto {
					url: String
				}

				type NotDogPhoto {
					url: String
				}

				union Photo = NotCatPhoto | NotDogPhoto
			`,
		},
		{
			"Different number of subtypes",
			`
				type CatPhoto {
					species: String
				}

				type DogPhoto {
					species: String
				}

				union Photo = CatPhoto | DogPhoto
			`,
			`
				type CatPhoto {
					url: String
				}

				type DogPhoto {
					url: String
				}

				type LemurPhoto {
					url: String
				}


				union Photo = CatPhoto | DogPhoto | LemurPhoto
			`,
		},
	})
}

func TestMergeSchema_unions(t *testing.T) {
	t.Parallel()
	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		originalSchema, err := graphql.LoadSchema(`
			type Foo {
				name: String!	
			}

			type Bar {
				lastName: String!
			}
			
			union Foobar = Foo | Bar
		`)
		if !assert.Nil(t, err, "original schema didn't parse") {
			return
		}

		// merge the schema with a compatible schema
		schema, err := testMergeSchemas(t, originalSchema, `
			type Baz {
				name: String!
			}

			type Qux {
				middleName: String!
			}

			union Bazqux = Baz | Qux
		`)
		if err != nil {
			t.Error(err.Error())
			return
		}

		possibleTypes := schema.GetPossibleTypes(schema.Types["Foobar"])
		if len(possibleTypes) != 2 {
			t.Errorf("Union has incorrect number of types. Expected 2, found %v", len(schema.GetPossibleTypes(schema.Types["Foobar"])))
			return
		}

		// keep the unique set of the types we visisted
		visited := Set{}
		for _, possibleType := range possibleTypes {
			visited.Add(possibleType.Name)
		}

		assert.True(t, visited["Foo"], "did not have Bar in possible type")
		assert.True(t, visited["Bar"], "did not have Baz in possible type")

		possibleTypes = schema.GetPossibleTypes(schema.Types["Bazqux"])
		if len(possibleTypes) != 2 {
			t.Errorf("Union has incorrect number of types. Expected 2, found %v", len(schema.GetPossibleTypes(schema.Types["Bazqux"])))
			return
		}

		visited = Set{}
		for _, possibleType := range possibleTypes {
			visited.Add(possibleType.Name)
		}

		assert.True(t, visited["Baz"], "did not have Bar in possible type")
		assert.True(t, visited["Qux"], "did not have Baz in possible type")
	})
}

func TestMergeSchema_interfaces(t *testing.T) {
	t.Parallel()
	t.Run("Matching", func(t *testing.T) {
		t.Parallel()
		// the directive that we are always comparing to
		originalSchema, err := graphql.LoadSchema(`
			interface Foo {
				name: String!
			}

			type User implements Foo {
				name: String!
			}
		`)
		// make sure nothing went wrong
		if !assert.Nil(t, err, "original schema didn't parse") {
			return
		}

		// merge the schema with one that should work
		schema, err := testMergeSchemas(t, originalSchema, `
			interface Foo {
				name: String!
			}

			type NotUser implements Foo {
				name: String!
			}
		`)
		if err != nil {
			t.Error(err.Error())
			return
		}

		possibleTypes := schema.GetPossibleTypes(schema.Types["Foo"])
		// we need to make sure that the interface has 3 possible types: Foo, User, and NotUser
		if len(possibleTypes) != 3 {
			t.Errorf("Interface has incorrect number of types. Expected 3, found %v", len(schema.GetPossibleTypes(schema.Types["Foo"])))
			return
		}

		// keep the unique set of the types we visisted
		visited := Set{}
		for _, possibleType := range possibleTypes {
			visited.Add(possibleType.Name)
		}

		assert.True(t, visited["Foo"], "did not have Foo in possible type")
		assert.True(t, visited["User"], "did not have User in possible type")
		assert.True(t, visited["NotUser"], "did not have NotUser in possible type")
	})
	t.Run("Implements interface", func(t *testing.T) {
		t.Parallel()
		originalSchema, err := graphql.LoadSchema(`
			interface Node {
				id: ID!
			}
			interface Foo implements Node {
				id: ID!
				name: String!
			}

			type User implements Foo & Node {
				id: ID!
				name: String!
			}
		`)
		require.NoError(t, err, "original schema didn't parse")

		schema, err := testMergeSchemas(t, originalSchema, `
			interface Node {
				id: ID!
			}

			interface Foo implements Node {
				id: ID!
				name: String!
			}

			type NotUser implements Foo & Node {
				id: ID!
				name: String!
			}
		`)
		require.NoError(t, err)

		possibleTypes := func(typeName string) []string {
			var types []string
			for _, def := range schema.GetPossibleTypes(schema.Types[typeName]) {
				types = append(types, def.Name)
			}
			return types
		}

		assert.ElementsMatch(t, []string{"Foo", "User", "NotUser"}, possibleTypes("Foo"))
		assert.ElementsMatch(t, []string{typeNameNode, "Foo", "User", "NotUser"}, possibleTypes(typeNameNode))
	})

	// the table we are testing
	testMergeRunNegativeTable(t, []testMergeTableRow{
		{
			"Different Field Directives",
			`
				directive @foo on FIELD_DEFINITION

				interface Foo {
					name: String! @foo
				}
			`,
			`
				directive @bar on FIELD_DEFINITION

				interface Foo {
					name: String! @bar
				}
			`,
		},
		{
			"Different Field Types",
			`
				interface Foo {
					name: String!
				}
			`,
			`
				interface Foo {
					name: String
				}
			`,
		},
		{
			"Different interface types",
			`
				interface Foo {
					name: String!
				}
			`,
			`
				interface Foo {
					name: String
				}
			`,
		},
		{
			"Different Fields",
			`
				interface Foo {
					name: String!
				}
			`,
			`
				interface Foo {
					name: String!
					lastName: String!
				}
			`,
		},
		{
			"Different Arguments",
			`
				interface Foo {
					name: String!
				}
			`,
			`
				interface Foo {
					name(foo: String): String!
				}
			`,
		},
	})
}

type testMergeTableRow struct {
	Message string
	Schema1 string
	Schema2 string
}

func testMergeRunNegativeTable(t *testing.T, table []testMergeTableRow) {
	t.Helper()
	for _, row := range table {
		t.Run(row.Message, func(t *testing.T) {
			t.Helper()
			t.Parallel()
			original, err := graphql.LoadSchema(row.Schema1)
			if err != nil {
				t.Errorf("Failed to load schema:\n%s", row.Schema1)
				t.Fatal(err)
			}

			// we're assuming the test needs to fail
			_, err = testMergeSchemas(t, original, row.Schema2)
			if err == nil {
				t.Error("Did not encounter an error when one was expected")
			}
		})
	}
}

func testMergeSchemas(t *testing.T, schema1 *ast.Schema, schema2Str string) (*ast.Schema, error) {
	t.Helper()
	// create a schema with the provided content
	schema2, err := graphql.LoadSchema(schema2Str)
	if err != nil {
		t.Errorf("Failed to load schema:\n%s", schema2Str)
		t.Fatal(err)
	}

	// create remote schemas with each
	gateway, err := New([]*graphql.RemoteSchema{
		{Schema: schema1, URL: "url1"},
		{Schema: schema2, URL: "url2"},
	})
	if err != nil {
		return nil, err
	}

	return gateway.schema, err
}

func TestMergeSchemaDifferentSetsOfInterfaces(t *testing.T) {
	t.Parallel()
	// Thing of schema1 implements one interface
	// Thing of schema2 implements two interfaces

	schema1, err := graphql.LoadSchema(
		`
		type Query {
			node(id: ID!): Node
			Thing(id: ID!): Thing
		}

		interface Node {
			id: ID!
		}
				
		type Thing implements Node {
			id: ID!
			foo: String!
		}
	`,
	)
	assert.Nil(t, err)
	schema2, err := graphql.LoadSchema(
		`
		type Query {
			node(id: ID!): Node
			Thing(id: ID!): Thing
		}
				
		interface Node {
			id: ID!
		}
		
		interface MetaData {
			created_at: String!
		}
		
		type Thing implements Node & MetaData {
			id: ID!
			bar: String!
			created_at: String!
		}
	`,
	)
	assert.Nil(t, err)

	_, err = New([]*graphql.RemoteSchema{
		{Schema: schema2, URL: "url1"},
		{Schema: schema1, URL: "url2"},
	})
	assert.Nil(t, err)
}

func TestMergeSchema_flexibleDeterministicMerges(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		name         string
		schemas      []string
		expectSchema string
	}{
		{
			name: "Conflicting field descriptions",
			schemas: []string{
				`
				type User {
					"description"
					firstName: String!
				}
			`,
				`
				type User {
					"other-description"
					firstName: String!
				}
			`,
			},
			expectSchema: `
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
type User {
	"""
	description
	"""
	firstName: String!
}
`,
		},
		{
			name: "Conflicting field descriptions, first non-empty wins",
			schemas: []string{
				`
				type User {
					firstName: String!
				}
			`,
				`
				type User {
					"description"
					firstName: String!
				}
			`,
			},
			expectSchema: `
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
type User {
	"""
	description
	"""
	firstName: String!
}
`,
		},
		{
			name: "Conflicting type descriptions",
			schemas: []string{
				`
				"User represents a customer"
				type User {
					firstName: String!
				}
			`,
				`
				"User represents a customer or a bot"
				type User {
					firstName: String!
				}
			`,
			},
			expectSchema: `
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
"""
User represents a customer
"""
type User {
	firstName: String!
}
`,
		},
		{
			name: "Conflicting type descriptions, first non-empty wins",
			schemas: []string{
				`
				type User {
					firstName: String!
				}
			`,
				`
				"User represents a customer"
				type User {
					firstName: String!
				}
			`,
			},
			expectSchema: `
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
"""
User represents a customer
"""
type User {
	firstName: String!
}
`,
		},
		{
			name: "Different directive description",
			schemas: []string{
				`
				"other-description"
				directive @foo on FIELD_DEFINITION
			`,
				`
				"description"
				directive @foo on FIELD_DEFINITION
			`,
			},
			expectSchema: `
"""
other-description
"""
directive @foo on FIELD_DEFINITION
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Different directive description, first non-empty wins",
			schemas: []string{
				`
				directive @foo on FIELD_DEFINITION
			`,
				`
				"description"
				directive @foo on FIELD_DEFINITION
			`,
			},
			expectSchema: `
"""
description
"""
directive @foo on FIELD_DEFINITION
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting enum value descriptions",
			schemas: []string{
				`
				enum Foo {
					"description"
					Bar
				}
			`,
				`
				enum Foo {
					"other-description"
					Bar
				}
			`,
			},
			expectSchema: `
enum Foo {
	"""
	description
	"""
	Bar
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting enum value descriptions, first non-empty wins",
			schemas: []string{
				`
				enum Foo {
					Bar
				}
			`,
				`
				enum Foo {
					"description"
					Bar
				}
			`,
			},
			expectSchema: `
enum Foo {
	"""
	description
	"""
	Bar
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting enum descriptions",
			schemas: []string{
				`
				"description"
				enum Foo {
					Bar
				}
			`,
				`
				"other-description"
				enum Foo {
					Bar
				}
			`,
			},
			expectSchema: `
"""
description
"""
enum Foo {
	Bar
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting enum descriptions, first non-empty wins",
			schemas: []string{
				`
				enum Foo {
					Bar
				}
			`,
				`
				"description"
				enum Foo {
					Bar
				}
			`,
			},
			expectSchema: `
"""
description
"""
enum Foo {
	Bar
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting interface descriptions",
			schemas: []string{
				`
				"description"
				interface Foo {
					name: String
				}
			`,
				`
				"other-description"
				interface Foo {
					name: String
				}
			`,
			},
			expectSchema: `
"""
description
"""
interface Foo {
	name: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting interface descriptions, first non-empty wins",
			schemas: []string{
				`
				interface Foo {
					name: String
				}
			`,
				`
				"description"
				interface Foo {
					name: String
				}
			`,
			},
			expectSchema: `
"""
description
"""
interface Foo {
	name: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting argument descriptions",
			schemas: []string{
				`
				type Foo {
					name(
						"description"
						arg1: String
					): String
				}
			`,
				`
				type Foo {
					name(
						"other-description"
						arg1: String
					): String
				}
			`,
			},
			expectSchema: `
type Foo {
	name(
		"""
		description
		"""
		arg1: String
	): String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			name: "Conflicting argument descriptions, first non-empty wins",
			schemas: []string{
				`
				type Foo {
					name(
						arg1: String
					): String
				}
			`,
				`
				type Foo {
					name(
						"description"
						arg1: String
					): String
				}
			`,
			},
			expectSchema: `
type Foo {
	name(
		"""
		description
		"""
		arg1: String
	): String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if len(tc.schemas) < 1 {
				t.Fatal("Test case must include 1 or more schemas")
			}
			currentSchema, err := graphql.LoadSchema(tc.schemas[0])
			if err != nil {
				t.Fatal(err)
			}

			for _, s := range tc.schemas[1:] {
				currentSchema, err = testMergeSchemas(t, currentSchema, s)
				if err != nil {
					t.Fatal(err)
				}
			}
			var currentSchemaBuf bytes.Buffer
			formatter.NewFormatter(&currentSchemaBuf).FormatSchema(currentSchema)
			currentSchemaStr := strings.TrimSpace(currentSchemaBuf.String())
			assert.Equal(t, strings.TrimSpace(tc.expectSchema), currentSchemaStr)
		})
	}
}

func TestMergeSchema_multipleInterfaces(t *testing.T) {
	t.Parallel()
	currentSchema, err := graphql.LoadSchema(`
		interface Node {
			id: ID!
		}

		interface Foo {
			foo: String
		}

		type Bar implements Node & Foo {
			id: ID!
			foo: String
		}
	`)
	if err != nil {
		t.Fatal(err)
	}
	currentSchema, err = testMergeSchemas(t, currentSchema, `
		interface Node {
			id: ID!
		}

		interface Baz {
			baz: String
		}

		type Bar implements Node & Baz {
			id: ID!
			baz: String
		}
	`)
	if err != nil {
		t.Fatal(err)
	}

	var currentSchemaBuf bytes.Buffer
	formatter.NewFormatter(&currentSchemaBuf).FormatSchema(currentSchema)
	currentSchemaStr := strings.TrimSpace(currentSchemaBuf.String())
	assert.Equal(t, strings.TrimSpace(`
type Bar implements Baz & Foo & Node {
	id: ID!
	foo: String
	baz: String
}
interface Baz {
	baz: String
}
interface Foo {
	foo: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`), currentSchemaStr)
}

func TestMergeSchema_directiveLocations(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		description        string
		schema1, schema2   string
		expectMergedSchema string
		expectErr          string
	}{
		{
			description: "same locations",
			schema1:     `directive @foo on INPUT_OBJECT | INPUT_FIELD_DEFINITION`,
			schema2:     `directive @foo on INPUT_OBJECT | INPUT_FIELD_DEFINITION`,
			expectMergedSchema: `
directive @foo on INPUT_FIELD_DEFINITION | INPUT_OBJECT
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "merge type system locations",
			schema1:     `directive @foo on SCHEMA | OBJECT`,
			schema2:     `directive @foo on SCALAR | OBJECT`,
			expectMergedSchema: `
directive @foo on OBJECT | SCALAR | SCHEMA
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "do not merge executable locations",
			schema1:     `directive @foo on FIELD | QUERY`,
			schema2:     `directive @foo on FRAGMENT_DEFINITION | QUERY`,
			expectErr:   `@foo (directive): conflict in locations: do not have the same executable locations: exclusive to first = [FIELD], exclusive to second = [FRAGMENT_DEFINITION]`,
		},
		{
			description: "merge shared executable locations and mixed type system locations",
			schema1:     `directive @foo on FIELD | SCHEMA | OBJECT`,
			schema2:     `directive @foo on FIELD | SCALAR`,
			expectMergedSchema: `
directive @foo on FIELD | OBJECT | SCALAR | SCHEMA
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
	} {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			currentSchema, err := graphql.LoadSchema(tc.schema1)
			if err != nil {
				t.Fatal(err)
			}
			currentSchema, err = testMergeSchemas(t, currentSchema, tc.schema2)
			if tc.expectErr != "" {
				assert.EqualError(t, err, tc.expectErr)
				return
			}
			require.NoError(t, err)

			var currentSchemaBuf bytes.Buffer
			formatter.NewFormatter(&currentSchemaBuf).FormatSchema(currentSchema)
			currentSchemaStr := strings.TrimSpace(currentSchemaBuf.String())
			assert.Equal(t, strings.TrimSpace(tc.expectMergedSchema), currentSchemaStr)
		})
	}
}

func TestMergeSchema_builtInDirectiveArguments(t *testing.T) {
	t.Parallel()
	// Newer versions of the spec declare the reason of @deprecated as non-null,
	// and graphql-go >= 1.10.0 follows them. Other servers still send a nullable one.
	const (
		nullable = `directive @deprecated(reason: String = "No longer supported") on ENUM_VALUE | FIELD_DEFINITION`
		nonNull  = `directive @deprecated(reason: String! = "No longer supported") on ENUM_VALUE | FIELD_DEFINITION`
	)
	for _, tc := range []struct {
		description      string
		schema1, schema2 string
		expectReasonType string
	}{
		{"nullable first", nullable, nonNull, "String"},
		{"non-null first", nonNull, nullable, "String!"},
	} {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			schema, err := graphql.LoadSchema(tc.schema1)
			require.NoError(t, err)
			schema, err = testMergeSchemas(t, schema, tc.schema2)
			require.NoError(t, err)
			assert.Equal(t, tc.expectReasonType, schema.Directives["deprecated"].Arguments.ForName("reason").Type.String())
		})
	}
}

func TestMergeSchema_directives(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		description        string
		schema1, schema2   string
		expectMergedSchema string
		expectErr          string
	}{
		{
			description: "identical custom directives on type",
			schema1: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			schema2: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			expectMergedSchema: `
directive @foo on OBJECT
type Bar @foo {
	baz: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "custom directives only on first schema type",
			schema1: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			schema2: `
type Bar {
	baz: String
}
`,
			expectMergedSchema: `
directive @foo on OBJECT
type Bar @foo {
	baz: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "custom directives only on second schema type",
			schema1: `
type Bar {
	baz: String
}
`,
			schema2: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			expectMergedSchema: `
directive @foo on OBJECT
type Bar @foo {
	baz: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "identical custom directives on both schemas type",
			schema1: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			schema2: `
directive @foo on OBJECT

type Bar @foo {
	baz: String
}
`,
			expectMergedSchema: `
directive @foo on OBJECT
type Bar @foo {
	baz: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "repeated custom directives on first schemas type",
			schema1: `
directive @foo repeatable on OBJECT

type Bar @foo @foo {
	baz: String
}
`,
			schema2: `
type Bar {
	baz: String
}
`,
			expectMergedSchema: `
directive @foo repeatable on OBJECT
type Bar @foo @foo {
	baz: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "different built-in and custom directives on both schemas field definition",
			schema1: `
type Biff {
	biff: String @deprecated
}
`,
			schema2: `
directive @foo on FIELD_DEFINITION
type Biff {
	biff: String @foo
}
`,
			expectMergedSchema: `
directive @foo on FIELD_DEFINITION
type Biff {
	biff: String @deprecated @foo
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "many repeated and unique custom directives on both schemas type",
			schema1: `
directive @foo(bar: Int!) repeatable on OBJECT
directive @baz on OBJECT

type Biff @foo(bar: 1) @baz @foo(bar: 2) {
	biff: String
}
`,
			schema2: `
directive @foo(bar: Int!) repeatable on OBJECT
directive @baz on OBJECT

type Biff @foo(bar: 1) @baz @foo(bar: 2) {
	biff: String
}
`,
			expectMergedSchema: `
directive @baz on OBJECT
directive @foo(bar: Int!) repeatable on OBJECT
type Biff @foo(bar: 1) @baz @foo(bar: 2) {
	biff: String
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "custom directive lists of different length on both schemas type",
			schema1: `
directive @foo on OBJECT
directive @baz on OBJECT

type Biff @foo {
	biff: String
}
`,
			schema2: `
directive @foo on OBJECT
directive @baz on OBJECT

type Biff @foo @baz {
	biff: String
}
`,
			expectErr: `Biff (OBJECT): directives with potentially significant ordering were not of the same length: @foo != @foo @baz`,
		},
		{
			description: "differently ordered built-in and custom directive lists on different schemas",
			schema1: `
directive @foo on FIELD_DEFINITION
directive @bar on FIELD_DEFINITION

type Biff {
	biff: String @foo @bar @deprecated
}
`,
			schema2: `
directive @foo on FIELD_DEFINITION
directive @bar on FIELD_DEFINITION

type Biff {
	biff: String @foo @deprecated @bar
}
`,
			expectMergedSchema: `
directive @bar on FIELD_DEFINITION
directive @foo on FIELD_DEFINITION
type Biff {
	biff: String @deprecated @foo @bar
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "different built-in and custom directive lists on different schemas",
			schema1: `
directive @foo on FIELD_DEFINITION

type Biff {
	biff: String @foo
}
`,
			schema2: `
type Biff {
	biff: String @deprecated
}
`,
			expectMergedSchema: `
directive @foo on FIELD_DEFINITION
type Biff {
	biff: String @deprecated @foo
}
interface Node {
	id: ID!
}
type Query {
	node(id: ID!): Node
}
`,
		},
		{
			description: "different custom directive lists of equal length on both schemas type",
			schema1: `
directive @foo(bar: Int!) repeatable on OBJECT

type Biff @foo(bar: 1) @foo(bar: 2) {
	biff: String
}
`,
			schema2: `
directive @foo(bar: Int!) repeatable on OBJECT

type Biff @foo(bar: 2) @foo(bar: 1) {
	biff: String
}
`,
			expectErr: `Biff (OBJECT): directives with potentially significant ordering at index #0 are not equal: @foo(bar: 1) @foo(bar: 2) != @foo(bar: 2) @foo(bar: 1): argument "bar" values are not equal: encountered different raw values: 1 != 2`,
		},
		{
			description: "differently ordered custom directive lists of equal length on both schemas type",
			schema1: `
directive @foo on OBJECT
directive @baz on OBJECT

type Biff @foo @baz {
	biff: String
}
`,
			schema2: `
directive @foo on OBJECT
directive @baz on OBJECT

type Biff @baz @foo {
	biff: String
}
`,
			expectErr: `Biff (OBJECT): directives with potentially significant ordering at index #0 are not equal: @foo @baz != @baz @foo: directives do not have the same name`,
		},
		{
			description: "non-repeatable directive used twice with different arguments",
			schema1: `
scalar Biff @specifiedBy(url: "foo")
`,
			schema2: `
scalar Biff @specifiedBy(url: "bar")
`,
			expectErr: `Biff (SCALAR): conflict in scalar value directives: cannot merge unordered directives in '@specifiedBy(url: "foo")' and '@specifiedBy(url: "bar")': found unique, non-repeatable directive: @specifiedBy(url: "bar")`,
		},
	} {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			currentSchema, err := graphql.LoadSchema(tc.schema1)
			if err != nil {
				t.Fatal(err)
			}
			currentSchema, err = testMergeSchemas(t, currentSchema, tc.schema2)
			if tc.expectErr != "" {
				assert.EqualError(t, err, tc.expectErr)
				return
			}
			require.NoError(t, err)

			var currentSchemaBuf bytes.Buffer
			formatter.NewFormatter(&currentSchemaBuf).FormatSchema(currentSchema)
			currentSchemaStr := strings.TrimSpace(currentSchemaBuf.String())
			assert.Equal(t, strings.TrimSpace(tc.expectMergedSchema), currentSchemaStr)
		})
	}
}

func TestDiffSets(t *testing.T) {
	t.Parallel()
	for _, tc := range []struct {
		description                     string
		left, right                     iter.Seq[int]
		expectOnlyLeft, expectOnlyRight []int
		expectAreEqualSets              bool
	}{
		{
			description:        "equal sets",
			left:               slices.Values([]int{1, 2, 3}),
			right:              slices.Values([]int{1, 2, 3}),
			expectAreEqualSets: true,
		},
		{
			description:    "unique in left",
			left:           slices.Values([]int{1, 2, 3, 4}),
			right:          slices.Values([]int{1, 2, 3}),
			expectOnlyLeft: []int{4},
		},
		{
			description:     "unique in right",
			left:            slices.Values([]int{1, 2, 3}),
			right:           slices.Values([]int{1, 2, 3, 4}),
			expectOnlyRight: []int{4},
		},
		{
			description:    "unique in left stable ordering",
			left:           slices.Values([]int{1, 2, 3, 4}),
			right:          slices.Values([]int{1, 3}),
			expectOnlyLeft: []int{2, 4},
		},
		{
			description:     "unique in right stable ordering",
			left:            slices.Values([]int{1, 3}),
			right:           slices.Values([]int{1, 2, 3, 4}),
			expectOnlyRight: []int{2, 4},
		},
	} {
		t.Run(tc.description, func(t *testing.T) {
			t.Parallel()
			onlyLeft, onlyRight, areEqualSets := diffSets(tc.left, tc.right)
			assert.Equal(t, tc.expectOnlyLeft, onlyLeft)
			assert.Equal(t, tc.expectOnlyRight, onlyRight)
			assert.Equal(t, tc.expectAreEqualSets, areEqualSets)
		})
	}
}
