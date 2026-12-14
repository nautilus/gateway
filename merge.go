package gateway

import (
	"errors"
	"fmt"
	"iter"
	"maps"
	"slices"
	"sort"
	"strings"

	"github.com/vektah/gqlparser/v2/ast"
)

// Merger is an interface for structs that are capable of taking a list of schemas and returning something that resembles
// a "merge" of those schemas.
type Merger interface {
	Merge([]*ast.Schema) (*ast.Schema, error)
}

// MergerFunc is a wrapper of a function of the same signature as Merger.Merge
type MergerFunc func([]*ast.Schema) (*ast.Schema, error)

// Merge invokes and returns the wrapped function
func (m MergerFunc) Merge(sources []*ast.Schema) (*ast.Schema, error) {
	return m(sources)
}

// mergeSchemas takes in a bunch of schemas and merges them into one. Following the strategies outlined here:
// https://github.com/nautilus/gateway/blob/master/docs/mergingStrategies.md
func mergeSchemas(sources []*ast.Schema) (*ast.Schema, error) {
	// a placeholder schema we will build up using the sources
	result := &ast.Schema{
		Types:         map[string]*ast.Definition{},
		PossibleTypes: map[string][]*ast.Definition{},
		Implements:    map[string][]*ast.Definition{},
		Directives:    map[string]*ast.DirectiveDefinition{},
	}

	// merging the schemas has to happen in 2 passes per definnition. The first groups definitions into different
	// categories. Interfaces need to be validated before we can add the types that implement them
	types := map[string][]*ast.Definition{}
	directives := map[string][]*ast.DirectiveDefinition{}
	interfaces := map[string][]*ast.Definition{}

	// we have to visit each source schema
	for _, schema := range sources {
		// add each type declared by the source schema to the one we are building up
		for name, definition := range schema.Types {
			// if the definition is an interface
			if definition.Kind == ast.Interface {
				// ad it to the list
				interfaces[name] = append(interfaces[name], definition)
			} else {
				types[name] = append(types[name], definition)
			}
		}

		// add each directive to the list
		for name, definition := range schema.Directives {
			directives[name] = append(directives[name], definition)
		}
	}

	// merge each interface into one
	for name, definitions := range interfaces {
		for _, definition := range definitions {
			// look up if the type is already registered in the aggregate
			previousDefinition, exists := result.Types[name]

			// if we haven't seen it before
			if !exists {
				// use the declaration that we got from the new schema
				result.Types[name] = definition

				result.AddPossibleType(name, definition)
				for _, interfaceName := range definition.Interfaces {
					result.AddPossibleType(interfaceName, definition)
				}

				// we're done with this definition
				continue
			}

			previousDefinition, err := mergeInterfaces(previousDefinition, definition)
			if err != nil {
				return nil, err
			}
			result.Types[name] = previousDefinition
		}
	}

	possibleTypesSet := map[string]Set{}

	// merge each definition of each type into one
	for name, definitions := range types {
		if _, exists := possibleTypesSet[name]; !exists {
			possibleTypesSet[name] = Set{}
		}
		for _, definition := range definitions {
			// look up if the type is already registered in the aggregate
			previousDefinition, exists := result.Types[name]

			// if we haven't seen it before
			if !exists {
				// use the declaration that we got from the new schema
				result.Types[name] = definition

				if definition.Kind == ast.Union {
					for _, possibleType := range definition.Types {
						for _, typedef := range types[possibleType] {
							if !possibleTypesSet[name].Has(typedef.Name) {
								possibleTypesSet[name].Add(typedef.Name)
								result.AddPossibleType(name, typedef)
							}
						}
					}
				} else {
					// register the type as an implementer of itself
					result.AddPossibleType(name, definition)
				}

				// each interface that this type implements needs to be registered
				for _, iface := range definition.Interfaces {
					result.AddPossibleType(iface, definition)
					result.AddImplements(definition.Name, result.Types[definition.Name])
				}

				// we're done with this type
				continue
			}

			// we only want one copy of the internal stuff
			if strings.HasPrefix(definition.Name, "__") {
				continue
			}

			// unify handling of errors for merging
			var err error

			switch definition.Kind {
			case ast.Object:
				previousDefinition, err = mergeObjectTypes(previousDefinition, definition)
			case ast.Interface:
				previousDefinition, err = mergeInterfaces(previousDefinition, definition)
			case ast.InputObject:
				previousDefinition, err = mergeInputObjects(previousDefinition, definition)
			case ast.Enum:
				previousDefinition, err = mergeEnums(previousDefinition, definition)
			case ast.Scalar:
				previousDefinition, err = mergeScalars(previousDefinition, definition)
			case ast.Union:
				previousDefinition, err = mergeUnions(previousDefinition, definition)
			}

			if err != nil {
				return nil, fmt.Errorf("%s (%s): %w", definition.Name, definition.Kind, err)
			}
			result.Types[name] = previousDefinition
		}
	}

	// merge each directive definition together
	for name, definitions := range directives {
		for _, definition := range definitions {
			// look up if the type is already registered in the aggregate
			previousDefinition, exists := result.Directives[name]

			// if we haven't seen it before
			if !exists {
				// use the declaration that we got from the new schema
				result.Directives[name] = definition

				// we're done with this type
				continue
			}

			// we have to merge the 2 directives
			previousDefinition, err := mergeDirectives(previousDefinition, definition)
			if err != nil {
				return nil, fmt.Errorf("@%s (directive): %w", definition.Name, err)
			}
			result.Directives[name] = previousDefinition
		}
	}

	// for now, just use the query type as the query type
	queryType := result.Types[typeNameQuery]
	mutationType := result.Types[typeNameMutation]
	subscriptionType := result.Types[typeNameSubscription]

	result.Query = queryType
	result.Mutation = mutationType
	result.Subscription = subscriptionType

	// we're done here
	return result, nil
}

func mergeInterfaces(previousDefinition *ast.Definition, newDefinition *ast.Definition) (*ast.Definition, error) {
	prevCopy := *previousDefinition
	// descriptions
	if prevCopy.Description == "" {
		prevCopy.Description = newDefinition.Description
	}

	// fields
	if len(previousDefinition.Fields) != len(newDefinition.Fields) {
		return nil, fmt.Errorf("inconsistent number of fields")
	}
	prevCopy.Fields = append(ast.FieldList{}, previousDefinition.Fields...)
	for ix, field := range prevCopy.Fields {
		// get the corresponding field in the other definition
		otherField := newDefinition.Fields.ForName(field.Name)

		var err error
		prevCopy.Fields[ix], err = mergeFields(field, otherField)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", field.Name, err)
		}
	}

	return &prevCopy, nil
}

func mergeObjectTypes(previousDefinition *ast.Definition, newDefinition *ast.Definition) (*ast.Definition, error) {
	prevCopy := *previousDefinition
	// descriptions
	if prevCopy.Description == "" {
		prevCopy.Description = newDefinition.Description
	}

	// interfaces
	prevCopy.Interfaces = mergeInterfaceNames(prevCopy.Interfaces, newDefinition.Interfaces)

	// we have to add the fields in the source definition with the one in the aggregate
	prevCopy.Fields = append(ast.FieldList{}, previousDefinition.Fields...)
	for _, newField := range newDefinition.Fields {
		// look up if we already know about this field
		prevIndex, prevField := findField(prevCopy.Fields, newField.Name)
		// if we already know about the field
		if prevField != nil {
			// and they aren't equal
			var err error
			prevCopy.Fields[prevIndex], err = mergeFields(prevField, newField)
			if err != nil {
				//  we don't allow 2 fields that have different types
				return nil, fmt.Errorf("field %s: %w", prevField.Name, err)
			}
		} else {
			// its safe to copy over the definition
			prevCopy.Fields = append(prevCopy.Fields, newField)
		}
	}

	// make sure that the 2 directive lists are the same
	var err error
	prevCopy.Directives, err = mergeDirectiveLists(previousDefinition.Directives, newDefinition.Directives)
	if err != nil {
		return nil, err
	}

	return &prevCopy, nil
}

func mergeInterfaceNames(interfaces1, interfaces2 []string) []string {
	interfacesSet := make(map[string]struct{})
	for _, i := range interfaces1 {
		interfacesSet[i] = struct{}{}
	}
	for _, i := range interfaces2 {
		interfacesSet[i] = struct{}{}
	}
	var result []string
	for i := range interfacesSet {
		result = append(result, i)
	}
	sort.Strings(result)
	return result
}

func findField(fields ast.FieldList, fieldName string) (int, *ast.FieldDefinition) {
	for ix, field := range fields {
		if field.Name == fieldName {
			return ix, field
		}
	}
	return -1, nil
}

func mergeInputObjects(object1, object2 *ast.Definition) (*ast.Definition, error) {
	object1Copy := *object1

	// if the field list isn't the same
	var err error
	object1Copy.Fields, err = mergeFieldList(object1.Fields, object2.Fields)
	if err != nil {
		return nil, err
	}

	// check directives
	object1Copy.Directives, err = mergeDirectiveLists(object1.Directives, object2.Directives)
	if err != nil {
		return nil, err
	}

	return &object1Copy, nil
}

func mergeStringSliceEquivalent(slice1, slice2 []string) error {
	if len(slice1) != len(slice2) {
		return errors.New("object types have different number of entries")
	}
	if len(slice1) > 0 {
		// build a unique list of every interface
		previousInterfaces := Set{}
		for _, iface := range slice1 {
			previousInterfaces.Add(iface)
		}

		// make sure that the new definition is in the same interfaces
		for _, iface := range slice2 {
			if _, ok := previousInterfaces[iface]; !ok {
				return errors.New("inconsistent values")
			}
		}

	}

	return nil
}

func mergeEnums(previousDefinition *ast.Definition, newDefinition *ast.Definition) (*ast.Definition, error) {
	prevCopy := *previousDefinition

	// if we are merging an internal enums
	if strings.HasPrefix(previousDefinition.Name, "__") {
		// let it through without changing
		return &prevCopy, nil
	}

	if prevCopy.Description == "" {
		prevCopy.Description = newDefinition.Description
	}

	// if the two definitions dont have the same length
	if len(previousDefinition.EnumValues) != len(newDefinition.EnumValues) {
		return nil, fmt.Errorf("enum %s has an inconsistent definition in different services", newDefinition.Name)
	}
	// a set of values
	for ix, value := range prevCopy.EnumValues {
		// look up the valuein the new definition
		newValue := newDefinition.EnumValues.ForName(value.Name)

		var err error
		prevCopy.EnumValues[ix], err = mergeEnumValues(value, newValue)
		if err != nil {
			return nil, err
		}
	}

	// we're done
	return &prevCopy, nil
}

func mergeUnions(previousDefinition *ast.Definition, newDefinition *ast.Definition) (*ast.Definition, error) {
	// unions are defined by a list of strings that name the sub types

	// if the length of the 2 lists is not the same
	if len(previousDefinition.Types) != len(newDefinition.Types) {
		return nil, fmt.Errorf("union %s did not have a consistent number of sub types", previousDefinition.Name)
	}

	if err := mergeStringSliceEquivalent(previousDefinition.Types, newDefinition.Types); err != nil {
		return nil, err
	}

	// nothing is wrong
	return previousDefinition, nil
}

func mergeDirectives(previousDefinition *ast.DirectiveDefinition, newDefinition *ast.DirectiveDefinition) (*ast.DirectiveDefinition, error) {
	result := *previousDefinition // shallow copy to mutate merge result
	// keep the first description
	if result.Description == "" {
		result.Description = newDefinition.Description
	}

	// make sure the 2 directives can be placed on the same locations
	var err error
	result.Locations, err = mergeDirectiveLocations(result.Locations, newDefinition.Locations)
	if err != nil {
		return nil, fmt.Errorf("conflict in locations: %w", err)
	}

	// Every service declares the spec's own directives, and spec versions
	// differ in their arguments (@deprecated's reason is String or String!).
	if isBuiltInDirective(result.Name) {
		return &result, nil
	}

	// make sure the 2 definitions take the same arguments
	result.Arguments, err = mergeArgumentDefinitionList(result.Arguments, newDefinition.Arguments, result.Position.Src.BuiltIn)
	if err != nil {
		return nil, fmt.Errorf("conflict in arguments: %w", err)
	}

	// the 2 directives can coexist
	return &result, nil
}

func mergeEnumValues(value1, value2 *ast.EnumValueDefinition) (*ast.EnumValueDefinition, error) {
	value1Copy := *value1
	if value1Copy.Description == "" {
		value1Copy.Description = value2.Description
	}

	// if the 2 directives dont match
	var err error
	value1Copy.Directives, err = mergeDirectiveLists(value1.Directives, value2.Directives)
	if err != nil {
		return nil, fmt.Errorf("conflict in enum value directives: %w", err)
	}

	return &value1Copy, nil
}

func mergeScalars(value1, value2 *ast.Definition) (*ast.Definition, error) {
	value1Copy := *value1
	if value1Copy.Description == "" {
		value1Copy.Description = value2.Description
	}

	// if the 2 directives dont match
	var err error
	value1Copy.Directives, err = mergeDirectiveLists(value1.Directives, value2.Directives)
	if err != nil {
		return nil, fmt.Errorf("conflict in scalar value directives: %w", err)
	}

	return &value1Copy, nil
}

func mergeFieldList(list1, list2 ast.FieldList) (ast.FieldList, error) {
	if len(list1) != len(list2) {
		return nil, fmt.Errorf("inconsistent number of fields")
	}

	var list1Copy ast.FieldList
	for _, field := range list1 {
		// get the corresponding field in the other definition
		otherField := list2.ForName(field.Name)
		if otherField == nil {
			return nil, fmt.Errorf("could not find field %s", field.Name)
		}

		newField, err := mergeFields(field, otherField)
		if err != nil {
			return nil, fmt.Errorf("field %s: %w", field.Name, err)
		}
		list1Copy = append(list1Copy, newField)
	}

	return list1Copy, nil
}

func mergeFields(field1, field2 *ast.FieldDefinition) (*ast.FieldDefinition, error) {
	field1Copy := *field1
	// descriptions
	if field1Copy.Description == "" {
		field1Copy.Description = field2.Description
	}

	// fields
	if err := mergeTypesEqual(field1.Type, field2.Type); err != nil {
		return nil, fmt.Errorf("fields are not equal: %w", err)
	}

	// arguments
	var err error
	field1Copy.Arguments, err = mergeArgumentDefinitionList(field1.Arguments, field2.Arguments, false)
	if err != nil {
		return nil, fmt.Errorf("fields are not equal: %w", err)
	}

	// default values
	if err := mergeValuesEqual(field1.DefaultValue, field2.DefaultValue); err != nil {
		return nil, fmt.Errorf("fields are not equal: %w", err)
	}

	// directives
	field1Copy.Directives, err = mergeDirectiveLists(field1.Directives, field2.Directives)
	if err != nil {
		return nil, fmt.Errorf("fields are not equal: %w", err)
	}

	// nothing went wrong
	return &field1Copy, nil
}

// mergeDirectiveLists merges list1 with list2 or returns an error for an incompatible merge.
//
// A directive list merge is compatible if ALL of the following conditions are met.
// Note: ordered1 and ordered2 are list1 and list2 filtered to their ordered directives. Similar for unordered1, unordered2.
// See [splitSignificantlyOrderedDirectives] for details on "ordered" directives.
//
//  1. Both ordered1 and ordered2 are identical OR one is empty. Identical includes their args and relative ordering to one another.
//  2. unordered1 and unordered2 do not both include the same non-repeatable directive with different arguments. For example, merging '@specifiedBy(url: "foo")' with '@specifiedBy(url: "bar")' will fail because @specifiedBy is not repeatable.
func mergeDirectiveLists(list1, list2 ast.DirectiveList) (ast.DirectiveList, error) {
	ordered1, unordered1 := splitSignificantlyOrderedDirectives(list1)
	ordered2, unordered2 := splitSignificantlyOrderedDirectives(list2)

	ordered, err := mergeOrderedDirectiveLists(ordered1, ordered2)
	if err != nil {
		return nil, err
	}
	unordered, err := mergeUnorderedDirectiveLists(unordered1, unordered2)
	if err != nil {
		return nil, err
	}
	return append(unordered, ordered...), nil
}

// splitSignificantlyOrderedDirectives splits directives into potentially significant ordering and definitely unordered.
// The split uses stable ordering, so resulting values retain their original relative order.
// As a reminder, the GraphQL spec says directive order is significant: https://spec.graphql.org/October2021/#sec-Language.Directives.Directive-order-is-significant
//
// Only evaluates built-in directives with full confidence as definitely unordered. All others are potentially ordered.
// At time of writing, all built-in directives do not have significant ordering.
func splitSignificantlyOrderedDirectives(directives ast.DirectiveList) (potentiallyOrdered, definitelyUnordered ast.DirectiveList) {
	for _, d := range directives {
		if isBuiltInDirective(d.Name) {
			definitelyUnordered = append(definitelyUnordered, d)
		} else {
			potentiallyOrdered = append(potentiallyOrdered, d)
		}
	}
	return
}

func isBuiltInDirective(name string) bool {
	switch strings.ToLower(name) {
	case
		"deprecated",
		"include",
		"skip",
		"specifiedby":
		return true
	default:
		return false
	}
}

// mergeOrderedDirectiveLists validates A is identical to B OR one of them is empty, then returns the merged list.
// Otherwise returns a merge error.
func mergeOrderedDirectiveLists(a, b ast.DirectiveList) (ast.DirectiveList, error) {
	// If either list is empty, use the other as the merged list.
	if len(a) == 0 {
		return b, nil
	}
	if len(b) == 0 {
		return a, nil
	}
	if len(a) != len(b) {
		// they will never be the same
		return nil, fmt.Errorf("directives with potentially significant ordering were not of the same length: %s != %s", formatDirectives(a), formatDirectives(b))
	}
	for index := range a {
		if err := mergeDirectiveEqual(a[index], b[index]); err != nil {
			return nil, fmt.Errorf("directives with potentially significant ordering at index #%d are not equal: %s != %s: %w", index, formatDirectives(a), formatDirectives(b), err)
		}
	}
	return a, nil
}

// mergeUnorderedDirectiveLists merges unordered directive lists A and B by throwing away duplicates from B and appending the rest to A.
//
// Returns an error if a unique directive is detected that repeats a non-repeatable directive definition.
func mergeUnorderedDirectiveLists(a, b ast.DirectiveList) (ast.DirectiveList, error) {
	var uniqueBDirectives ast.DirectiveList
	for _, bDirective := range b {
		isUnique := true
		isRepeatedName := false
		for _, aDirective := range a {
			if bDirective.Name == aDirective.Name {
				isRepeatedName = true
			}
			if err := mergeDirectiveEqual(bDirective, aDirective); err == nil {
				isUnique = false
				break
			}
		}
		if isUnique {
			if isRepeatedName && !bDirective.Definition.IsRepeatable {
				return nil, fmt.Errorf("cannot merge unordered directives in '%s' and '%s': found unique, non-repeatable directive: %s", formatDirectives(a), formatDirectives(b), formatDirective(bDirective))
			}
			uniqueBDirectives = append(uniqueBDirectives, bDirective)
		}
	}
	return append(a, uniqueBDirectives...), nil
}

func mergeDirectiveEqual(directive1, directive2 *ast.Directive) error {
	// if their names aren't equal
	if directive1.Name != directive2.Name {
		return errors.New("directives do not have the same name")
	}

	// if their list of arguments aren't equal
	if err := mergeArgumentListEqual(directive1.Arguments, directive2.Arguments); err != nil {
		return err
	}

	// if the argumenst
	return nil
}

func mergeArgumentListEqual(list1, list2 ast.ArgumentList) error {
	// if the 2 lists are not the same length
	if len(list1) != len(list2) {
		// they will never be the same
		return errors.New("there were an inconsistent number of arguments")
	}

	// compare each argument to its counterpart in the other list
	for _, arg1 := range list1 {
		arg2 := list2.ForName(arg1.Name)
		if arg2 == nil {
			return fmt.Errorf("could not find the argument with name %s", arg1.Name)
		}

		// if the 2 arguments are not the same
		if err := mergeArgumentsEqual(arg1, arg2); err != nil {
			return err
		}
	}

	return nil
}

func mergeArgumentsEqual(arg1, arg2 *ast.Argument) error {
	// if the names aren't the same
	if arg1.Name != arg2.Name {
		return errors.New("names were not the same")
	}

	// if the values are different
	if err := mergeValuesEqual(arg1.Value, arg2.Value); err != nil {
		return fmt.Errorf("argument %q values are not equal: %w", arg1.Name, err)
	}

	// they're the same
	return nil
}

func mergeArgumentDefinitionList(list1, list2 ast.ArgumentDefinitionList, ignoreNewDefaultValue bool) (ast.ArgumentDefinitionList, error) {
	list1Copy := append(ast.ArgumentDefinitionList{}, list1...)
	// if the 2 lists are not the same length
	if len(list1) != len(list2) {
		// they will never be the same
		return nil, errors.New("there were an inconsistent number of arguments")
	}

	// compare each argument to its counterpart in the other list
	for ix, arg1 := range list1Copy {
		arg2 := list2.ForName(arg1.Name)
		if arg2 == nil {
			return nil, fmt.Errorf("could not find the argument with name %s", arg1.Name)
		}

		// if the 2 arguments are not the same
		var err error
		list1Copy[ix], err = mergeArgumentDefinitions(arg1, arg2, ignoreNewDefaultValue)
		if err != nil {
			return nil, err
		}
	}

	return list1Copy, nil
}

func mergeArgumentDefinitions(prevArg *ast.ArgumentDefinition, newArg *ast.ArgumentDefinition, ignoreNewDefaultValue bool) (*ast.ArgumentDefinition, error) {
	result := *prevArg
	// descriptions
	if result.Description == "" {
		result.Description = newArg.Description
	}

	// check that the 2 types are equal
	if err := mergeTypesEqual(result.Type, newArg.Type); err != nil {
		return nil, err
	}

	// check that the 2 default values are equal
	if !ignoreNewDefaultValue { // use first arg's default value and ignore others, e.g. built-in directive argument default values
		if err := mergeValuesEqual(result.DefaultValue, newArg.DefaultValue); err != nil {
			return nil, err
		}
	}

	return &result, nil
}

func mergeValuesEqual(value1, value2 *ast.Value) error {
	// if one is null and the other isn't
	if (value1 == nil && value2 != nil) || (value1 != nil && value2 == nil) {
		return errors.New("one is a list the other isn't")
	}

	// if they are both nil values, there's no error
	if value1 == nil {
		return nil
	}

	// if the kinds are not the same
	if value1.Kind != value2.Kind {
		return fmt.Errorf("encountered inconsistent kinds: %d != %d", value1.Kind, value2.Kind)
	}
	// if the raw values are not the same
	if value1.Raw != value2.Raw {
		return fmt.Errorf("encountered different raw values: %s != %s", value1.Raw, value2.Raw)
	}

	return nil
}

func mergeTypesEqual(type1, type2 *ast.Type) error {
	// if one is null and the other isn't
	if (type1 == nil && type2 != nil) || (type1 != nil && type2 == nil) {
		return errors.New("one is a list the other isn't")
	}

	// if they are both nil types, there's no error
	if type1 == nil {
		return nil
	}

	// name
	if type1.NamedType != type2.NamedType {
		return errors.New("types do not have the same name")
	}

	// nullability
	if type1.NonNull != type2.NonNull {
		return errors.New("types do not have the same nullability constraints")
	}

	// subtypes (ie, non-null string)
	if err := mergeTypesEqual(type1.Elem, type2.Elem); err != nil {
		return err
	}

	// they're equal
	return nil
}

// Directives can be used on execution locations (a query) or on type system locations (a deprecated field).
//
// Gateway should not merge and share *different sets* of execution locations since these may not be supported by the respective service. For example:
//
//	A:   on EXECUTABLE1 | EXECUTABLE2 | TYPESYSTEM1
//	B:   on EXECUTABLE1 | TYPESYSTEM1
//	A+B: Fails. Executable location sets are not equal.
//
// Equal sets of executable locations are permitted, for example:
//
//	A:   on EXECUTABLE1
//	B:   on EXECUTABLE1 | TYPESYSTEM2
//	A+B: on EXECUTABLE1 | TYPESYSTEM2
//
// Gateway should merge and share type system locations since these are only defined and used in each respective service's schema. In other words, the services own their usage of those directives.
//
// Some implementations merge all locations irrespective of their kind. This could result in a
// runtime error or an ignored execution directive instead of an immediate query syntax error.
//
// From the spec: http://spec.graphql.org/October2021/#DirectiveLocation
//
//	DirectiveLocation :
//		ExecutableDirectiveLocation
//		TypeSystemDirectiveLocation
//	ExecutableDirectiveLocation :
//	  QUERY
//	  MUTATION
//	  SUBSCRIPTION
//	  FIELD
//	  FRAGMENT_DEFINITION
//	  FRAGMENT_SPREAD
//	  INLINE_FRAGMENT
//	  VARIABLE_DEFINITION
//	TypeSystemDirectiveLocation :
//	  SCHEMA
//	  SCALAR
//	  OBJECT
//	  FIELD_DEFINITION
//	  ARGUMENT_DEFINITION
//	  INTERFACE
//	  UNION
//	  ENUM
//	  ENUM_VALUE
//	  INPUT_OBJECT
//	  INPUT_FIELD_DEFINITION
func mergeDirectiveLocations(list1, list2 []ast.DirectiveLocation) ([]ast.DirectiveLocation, error) {
	if onlyLeft, onlyRight, areEqualSets := diffSets(
		potentialExecutableDirectiveLocations(list1),
		potentialExecutableDirectiveLocations(list2)); !areEqualSets {
		return nil, fmt.Errorf("do not have the same executable locations: exclusive to first = %v, exclusive to second = %v", onlyLeft, onlyRight)
	}

	resultSet := make(map[ast.DirectiveLocation]struct{})
	for _, l := range list1 {
		resultSet[l] = struct{}{}
	}
	for _, l := range list2 {
		resultSet[l] = struct{}{}
	}
	return slices.Sorted(maps.Keys(resultSet)), nil
}

// potentialExecutableDirectiveLocations returns likely executable directive locations.
// Only "likely" because new and unexpected location names should fall back to classifying as a more restrictive executable location.
//
// Check "not in the permissive set" (type system locations) rather than the restrictive set (executable locations).
// The kinds of locations can expand in future versions of the spec, so we should err on the side
// of denying new type system fields instead of allowing new executable fields.
func potentialExecutableDirectiveLocations(locations []ast.DirectiveLocation) iter.Seq[ast.DirectiveLocation] {
	return func(yield func(ast.DirectiveLocation) bool) {
		for _, l := range locations {
			if !isTypeSystemDirectiveLocation(l) {
				if !yield(l) {
					return
				}
			}
		}
	}
}

func isTypeSystemDirectiveLocation(d ast.DirectiveLocation) bool {
	switch d {
	case
		ast.LocationSchema,
		ast.LocationScalar,
		ast.LocationObject,
		ast.LocationFieldDefinition,
		ast.LocationArgumentDefinition,
		ast.LocationInterface,
		ast.LocationUnion,
		ast.LocationEnum,
		ast.LocationEnumValue,
		ast.LocationInputObject,
		ast.LocationInputFieldDefinition:
		return true
	case
		ast.LocationQuery,
		ast.LocationMutation,
		ast.LocationSubscription,
		ast.LocationField,
		ast.LocationFragmentDefinition,
		ast.LocationFragmentSpread,
		ast.LocationInlineFragment,
		ast.LocationVariableDefinition:
		return false
	default:
		return false
	}
}

func diffSets[Value comparable](left, right iter.Seq[Value]) (onlyLeft, onlyRight []Value, areEqualSets bool) {
	leftSet := make(map[Value]struct{})
	for l := range left {
		leftSet[l] = struct{}{}
	}
	rightSet := make(map[Value]struct{})
	for l := range right {
		rightSet[l] = struct{}{}
	}
	for value := range left {
		if _, alsoInRight := rightSet[value]; !alsoInRight {
			onlyLeft = append(onlyLeft, value)
		}
	}
	for value := range right {
		if _, alsoInLeft := leftSet[value]; !alsoInLeft {
			onlyRight = append(onlyRight, value)
		}
	}
	return onlyLeft, onlyRight, len(onlyLeft) == 0 && len(onlyRight) == 0
}

func formatDirectives(directives ast.DirectiveList) string {
	var directiveStrings []string
	for _, d := range directives {
		directiveStrings = append(directiveStrings, formatDirective(d))
	}
	return strings.Join(directiveStrings, " ")
}

func formatDirective(d *ast.Directive) string {
	if d == nil {
		return "<nil>"
	}
	return fmt.Sprintf("@%s%s", d.Name, formatArgs(d.Arguments))
}

func formatArgs(args ast.ArgumentList) string {
	if len(args) == 0 {
		return ""
	}
	var argStrings []string
	for _, arg := range args {
		argStrings = append(argStrings, formatArg(arg))
	}
	return fmt.Sprintf("(%s)", strings.Join(argStrings, ", "))
}

func formatArg(arg *ast.Argument) string {
	if arg == nil {
		return "<nil>"
	}
	return fmt.Sprintf("%s: %s", arg.Name, arg.Value.String())
}
