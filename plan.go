package gateway

import (
	"errors"
	"fmt"
	"maps"
	"slices"
	"sync"

	"github.com/vektah/gqlparser/v2"
	"github.com/vektah/gqlparser/v2/ast"

	"github.com/nautilus/graphql"
)

// QueryPlanStep represents a step in the plan required to fulfill a query.
type QueryPlanStep struct {
	// execution meta data
	InsertionPoint []string
	Then           []*QueryPlanStep

	// required info to generate the query
	Queryer      graphql.Queryer
	ParentType   string
	ParentID     string
	SelectionSet ast.SelectionSet

	// pre-generated query stuff
	QueryDocument       *ast.QueryDocument
	QueryString         string
	FragmentDefinitions ast.FragmentDefinitionList
	Variables           Set
}

// QueryPlan is the full plan to resolve a particular query
type QueryPlan struct {
	Operation           *ast.OperationDefinition
	RootStep            *QueryPlanStep
	FragmentDefinitions ast.FragmentDefinitionList
	FieldsToScrub       map[string][][]string
}

type newQueryPlanStepPayload struct {
	Plan           *QueryPlan
	Location       string
	SelectionSet   ast.SelectionSet
	ParentType     string
	Parent         *QueryPlanStep
	InsertionPoint []string
	Fragments      ast.FragmentDefinitionList
	Wrapper        ast.SelectionSet
}

// QueryPlanner is responsible for taking a string with a graphql query and returns
// the steps to fulfill it
type QueryPlanner interface {
	Plan(*PlanningContext) (QueryPlanList, error)
}

// PlannerWithQueryerFactory is an interface for planners with configurable queryer factories
type PlannerWithQueryerFactory interface {
	WithQueryerFactory(*QueryerFactory) QueryPlanner
}

// PlannerWithLocationFactory is an interface for planners with configurable location priorities
type PlannerWithLocationPriorities interface {
	WithLocationPriorities(priorities []string) QueryPlanner
}

// QueryerFactory is a function that returns the queryer to use depending on the context
type QueryerFactory func(ctx *PlanningContext, url string) graphql.Queryer

// Planner is meant to be embedded in other QueryPlanners to share configuration
type Planner struct {
	QueryerFactory *QueryerFactory
}

// MinQueriesPlanner does the most basic level of query planning
type MinQueriesPlanner struct {
	Planner
	LocationPriorities []string
}

// WithQueryerFactory returns a version of the planner with the factory set
func (p *MinQueriesPlanner) WithQueryerFactory(factory *QueryerFactory) QueryPlanner {
	p.QueryerFactory = factory
	return p
}

func (p *MinQueriesPlanner) WithLocationPriorities(priorities []string) QueryPlanner {
	p.LocationPriorities = priorities
	return p
}

// PlanningContext is the input struct to the Plan method
type PlanningContext struct {
	Query     string
	Schema    *ast.Schema
	Locations FieldURLMap
	Gateway   *Gateway
}

// Plan computes the nested selections that will need to be performed
func (p *MinQueriesPlanner) Plan(ctx *PlanningContext) (QueryPlanList, error) {
	// the first thing to do is to parse the query
	parsedQuery, e := gqlparser.LoadQuery(ctx.Schema, ctx.Query)
	if e != nil {
		return nil, e
	}

	// generate the plan
	plans, err := p.generatePlans(ctx, parsedQuery)
	if err != nil {
		return nil, err
	}

	flatSelection, err := graphql.ApplyFragments(parsedQuery.Operations[0].SelectionSet, parsedQuery.Fragments)
	if err != nil {
		return nil, err
	}

	// add the scrub fields
	err = p.generateScrubFields(plans, flatSelection)
	if err != nil {
		return nil, err
	}

	// we're done
	return plans, nil
}

func (p *MinQueriesPlanner) generatePlans(ctx *PlanningContext, query *ast.QueryDocument) (QueryPlanList, error) {
	// an accumulator
	plans := QueryPlanList{}

	for _, operation := range query.Operations {
		// each operation results in a new query
		plan := &QueryPlan{
			Operation:           operation,
			FragmentDefinitions: query.Fragments,
		}

		// add the plan to the top level list
		plans = append(plans, plan)

		// a channel to register new steps
		const maxConcurrentSteps = 50
		stepCh := make(chan *newQueryPlanStepPayload, maxConcurrentSteps)

		// a chan to get errors
		errCh := make(chan error)
		defer close(errCh)

		// a wait group to track the progress of goroutines
		stepWg := &sync.WaitGroup{}

		// get the type for the operation
		var operationType string
		switch operation.Operation {
		case ast.Mutation:
			operationType = typeNameMutation
		case ast.Subscription:
			operationType = typeNameSubscription
		case ast.Query:
			operationType = typeNameQuery
		default:
			operationType = typeNameQuery
		}

		// we are garunteed at least one query
		stepWg.Add(1)

		// start with an empty root step
		stepCh <- &newQueryPlanStepPayload{
			Plan:           plan,
			SelectionSet:   operation.SelectionSet,
			ParentType:     operationType,
			Location:       "",
			InsertionPoint: []string{},
			Fragments:      ast.FragmentDefinitionList{},
			Wrapper:        ast.SelectionSet{},
		}

		// start waiting for steps to be added
		// NOTE: i dont think this closure is necessary ¯\_(ツ)_/¯
		go func(newSteps chan *newQueryPlanStepPayload) {
		SelectLoop:
			// continuously drain the step channel
			for payload := range newSteps {
				step := &QueryPlanStep{
					Queryer:             p.GetQueryer(ctx, payload.Location),
					ParentType:          payload.ParentType,
					SelectionSet:        ast.SelectionSet{},
					InsertionPoint:      payload.InsertionPoint,
					Variables:           Set{},
					FragmentDefinitions: payload.Fragments,
				}

				// if there is a parent to this query
				if payload.Parent != nil {
					ctx.Gateway.logger.Debug("Adding step as dependency")
					// add the new step to the Then of the parent
					payload.Parent.Then = append(payload.Parent.Then, step)
				}
				// if we don't yet have a root step
				if plan.RootStep == nil {
					// use this one
					plan.RootStep = step
				}

				ctx.Gateway.logger.Debug(fmt.Sprintf(
					"Encountered new step: \n"+
						"\tParentType: %v \n"+
						"\tInsertion Point: %v \n"+
						"\tSelectionSet: \n%s",
					step.ParentType,
					payload.InsertionPoint,
					graphql.FormatSelectionSet(payload.SelectionSet),
				))

				// we are going to start walking down the operations selection set and let
				// the steps of the walk add any necessary selectedFields
				newSelection, err := p.extractSelection(ctx, &extractSelectionConfig{
					stepCh:         stepCh,
					stepWg:         stepWg,
					locations:      ctx.Locations,
					parentLocation: payload.Location,
					parentType:     step.ParentType,
					selection:      payload.SelectionSet,
					step:           step,
					insertionPoint: payload.InsertionPoint,
					plan:           payload.Plan,
					wrapper:        payload.Wrapper,
				})
				if err != nil {
					errCh <- err
					continue SelectLoop
				}

				// if some of the fields are from the same location as the field on the operation
				if newSelection != nil {
					// we have a selection set from one of the root operation fields in the same location
					// so add it to the query we are sending to the service
					step.SelectionSet = newSelection
				}

				// now that we're done processing the step we need to preconstruct the query that we
				// will be firing for this plan

				// we need to grab the list of variable definitions
				variableDefs := ast.VariableDefinitionList{}
				// we need to grab the variable definitions and values for each variable in the step
				for _, variable := range slices.Sorted(maps.Keys(step.Variables)) {
					// add the definition
					variableDefs = append(variableDefs, plan.Operation.VariableDefinitions.ForName(variable))
				}

				// build up the query document
				step.QueryDocument = plannerBuildQuery(ctx, plan.Operation.Name, step.ParentType, variableDefs, step.SelectionSet, step.FragmentDefinitions)

				// we also need to turn the query into a string
				queryString, err := graphql.PrintQuery(step.QueryDocument)
				if err != nil {
					errCh <- err
					continue SelectLoop
				}

				step.QueryString = queryString

				// we're done processing this step
				stepWg.Done()
			}
		}(stepCh)

		// there are 2 possible options:
		// - either the wait group finishes
		// - we get a messsage over the error chan

		// in order to wait for either, let's spawn a go routine
		// that waits until all of the steps are built and notifies us when its done
		doneCh := make(chan bool)
		defer close(doneCh)

		go func() {
			// when the wait group is finished
			stepWg.Wait()
			// push a value over the channel
			doneCh <- true
		}()

		// wait for either the error channel or done channel
		select {
		// there was an error
		case err := <-errCh:
			// bubble the error up
			return nil, err
		// we are done
		case <-doneCh:
			close(stepCh)
		}

	}

	// return the final plan
	return plans, nil
}

type extractSelectionConfig struct {
	stepCh chan *newQueryPlanStepPayload
	stepWg *sync.WaitGroup

	locations      FieldURLMap
	parentLocation string
	parentType     string
	step           *QueryPlanStep
	plan           *QueryPlan
	selection      ast.SelectionSet
	insertionPoint []string
	wrapper        ast.SelectionSet
}

// flattenSameUnionSelections flattens selection sets from inside a Union such that only member types or __typename are selected.
// This removes same-Union-type selections by flattening them so the planner can split requests for services that may not contain the Union type.
// It isn't quite recursive, just enough depth to merge the same-Union selection sets.
//
// For example querying this schema:
//
//	type Query {
//		foo: Foo
//	}
//
//	interface Node {
//		id: ID!
//	}
//
//	union Foo = Bar | Baz
//
//	type Bar implements Node {
//		id: ID!
//		bar: String
//		biff: String
//	}
//
//	type Baz implements Node {
//		id: ID!
//		baz: String
//		boo: String
//	}
//
// With this request:
//
//	query {
//		foo {
//			__typename
//			... {
//				... on Foo {
//					... on Bar {
//						bar
//					}
//				}
//			}
//			...fooFragment
//	        ... on Baz {
//	            boo
//	        }
//		}
//	}
//
//	fragment fooFragment on Foo {
//		... on Bar {
//			biff
//		}
//		... on Baz {
//			baz
//		}
//	}
//
// Results in this flattened plan (before splitting by service in [extractSelection]):
//
//	query {
//		foo {
//			__typename
//			... on Bar {
//				biff
//				bar
//			}
//			... on Baz {
//				baz
//				boo
//			}
//		}
//	}
//
// Notice how every selection set directly under field 'foo' with type 'Foo' has been collapsed, so the fragments are not nested with the same union type.
//
// __typename is the one field the spec allows directly on a union selection set (and clients like Apollo add
// it automatically). It is keyed by the union itself, since every service that defines the union can answer it.
func (p *MinQueriesPlanner) flattenSameUnionSelections(config *extractSelectionConfig, unionName string, selectionSet ast.SelectionSet) map[string]ast.SelectionSet {
	typedSelectionSets := make(map[string]ast.SelectionSet)
	for _, selection := range selectionSet {
		switch selection := selection.(type) {
		case *ast.Field:
			typedSelectionSets[unionName] = append(typedSelectionSets[unionName], selection)
		case *ast.InlineFragment:
			sameUnionSelections := map[string]ast.SelectionSet{
				selection.TypeCondition: selection.SelectionSet,
			}
			if selection.TypeCondition == "" || selection.TypeCondition == unionName {
				sameUnionSelections = p.flattenSameUnionSelections(config, unionName, selection.SelectionSet)
			}
			mergeTypedSelectionSets(typedSelectionSets, sameUnionSelections)
		case *ast.FragmentSpread:
			fragment := config.step.FragmentDefinitions.ForName(selection.Name)
			if fragment == nil {
				fragment = config.plan.FragmentDefinitions.ForName(selection.Name)
			}
			sameUnionSelections := map[string]ast.SelectionSet{
				fragment.TypeCondition: fragment.SelectionSet,
			}
			if fragment.TypeCondition == unionName {
				sameUnionSelections = p.flattenSameUnionSelections(config, unionName, fragment.SelectionSet)
			}
			mergeTypedSelectionSets(typedSelectionSets, sameUnionSelections)
		default:
			panic(fmt.Sprintf("unsupported selection type inside union: %T", selection)) // should be impossible to reach with an exhaustive switch
		}
	}
	return typedSelectionSets
}

func mergeTypedSelectionSets(destination, source map[string]ast.SelectionSet) {
	for typeName, selectionSet := range source {
		destination[typeName] = append(destination[typeName], selectionSet...)
	}
}

func (p *MinQueriesPlanner) extractSelection(ctx *PlanningContext, config *extractSelectionConfig) (ast.SelectionSet, error) {
	ctx.Gateway.logger.Debug("--- Extracting Selection ---")
	ctx.Gateway.logger.Debug("Parent location: ", config.parentLocation)

	// in order to group together fields in as few queries as possible, we need to group
	// the selection set by the location.
	locationFields, locationFragments, err := p.groupSelectionSet(ctx, config)
	if err != nil {
		return nil, err
	}

	ctx.Gateway.logger.Debug("Fields By Location: ", locationFields)

	// we only need to add an ID field if there are steps coming off of this insertion point
	checkForID := false

	// we have to make sure we spawn any more goroutines before this one terminates. This means that
	// we first have to look at any locations that are not the current one
	for location, selectionSet := range locationFields {
		if location == config.parentLocation {
			continue
		}

		// we are dealing with a selection to another location that isn't the current one
		ctx.Gateway.logger.Debug(fmt.Sprintf(
			"Adding the new step"+
				"\n\tParent Type: %s"+
				"\n\tLocation: %v"+
				"\n\tInsertion point: %v",
			config.parentType, location, config.insertionPoint,
		))

		// if there are selections in this bundle that are not from the parent location we need to add
		// id to the selection set
		checkForID = true

		// if we have a wrapper to add
		if len(config.wrapper) > 0 {
			ctx.Gateway.logger.Debug("wrapping selection", config.wrapper)

			// use the wrapped version
			selectionSet, err = p.wrapSelectionSet(ctx, config, locationFragments, location, selectionSet)
			if err != nil {
				return nil, err
			}
		}

		// since we're adding another step we need to wait for at least one more goroutine to finish processing
		config.stepWg.Add(1)
		// add the new step
		config.stepCh <- &newQueryPlanStepPayload{
			Plan:           config.plan,
			Parent:         config.step,
			InsertionPoint: config.insertionPoint,
			Wrapper:        config.wrapper,
			ParentType:     config.parentType,

			Location:     location,
			SelectionSet: selectionSet,
			Fragments:    locationFragments[location],
		}
	}

	// if we have to have an id field on this selection set
	if checkForID {
		// add the id field since duplicates are ignored
		locationFields[config.parentLocation] = append(locationFields[config.parentLocation], &ast.Field{Name: "id"})
	}

	// now we have to generate a selection set for fields that are coming from the same location as the parent
	currentLocationFields, ok := locationFields[config.parentLocation]
	if !ok {
		// there are no fields in the current location so we're done
		return ast.SelectionSet{}, nil
	}

	// build up a selection set for the parent
	finalSelection := ast.SelectionSet{}

	// we need to repeat this process for each field in the current location selection set
	for _, selection := range currentLocationFields {
		switch selection := selection.(type) {
		case *ast.Field:
			// if the targetField has a selection, it cannot be added naively to the parent. We first have to
			// modify its selection set to only include fields that are at the same location as the parent.
			if len(selection.SelectionSet) > 0 {
				// the insertion point for this field is the previous one with the new field name
				insertionPoint := copyStrings(config.insertionPoint)
				insertionPoint = append(insertionPoint, selection.Alias)

				// if this field is being wrapped in a fragment then we need to make sure
				// that any branches we kick off are still wrapped within the fragment.
				// if the field is being wrapped in any inline fragments (above or below),
				// we can get rid of them since the parent was responsible for handling
				wrapper := ast.SelectionSet{}
				if len(config.wrapper) > 0 {
					wrapper = config.wrapper[:1]
					if _, ok := wrapper[0].(*ast.InlineFragment); ok {
						wrapper = ast.SelectionSet{}
					}
				}

				ctx.Gateway.logger.Debug("found a thing with a selection. extracting to ", insertionPoint, ". Parent insertion", config.insertionPoint)
				fieldTypeName := coreFieldType(selection).Name()
				var subSelectionTypes map[string]ast.SelectionSet
				if ctx.Schema.Types[fieldTypeName].Kind == ast.Union {
					// Union types MUST be object types, and can't have fields of their own:
					// > GraphQL Unions represent an object that could be one of a list of GraphQL Object types, but provides for no guaranteed fields between those types.
					// > - https://spec.graphql.org/October2021/#sec-Unions
					//
					// Service schemas may not define a union type containing one of their shared types, and querying it on that service would result in an error.
					// For these cases, union selections MUST flatten into selected fragments on the union's named types,
					// so that each member type's fields are planned against the member type (not the union).
					// The planned fields are wrapped back into an inline fragment on the member type below.
					subSelectionTypes = p.flattenSameUnionSelections(config, fieldTypeName, selection.SelectionSet)
				} else {
					subSelectionTypes = map[string]ast.SelectionSet{fieldTypeName: selection.SelectionSet}
				}
				var subSelections ast.SelectionSet
				for _, typeName := range slices.Sorted(maps.Keys(subSelectionTypes)) {
					selectionSet := subSelectionTypes[typeName]
					// add any possible selections provided by this fields selections
					subSelection, err := p.extractSelection(ctx, &extractSelectionConfig{
						stepCh:         config.stepCh,
						stepWg:         config.stepWg,
						step:           config.step,
						locations:      config.locations,
						parentLocation: config.parentLocation,
						plan:           config.plan,

						parentType:     typeName,
						selection:      selectionSet,
						insertionPoint: insertionPoint,
						wrapper:        wrapper,
					})
					if err != nil {
						return nil, err
					}
					if typeName != fieldTypeName {
						subSelection = ast.SelectionSet{&ast.InlineFragment{
							TypeCondition: typeName,
							SelectionSet:  subSelection,
						}}
					}
					subSelections = append(subSelections, subSelection...)
				}

				ctx.Gateway.logger.Debug(fmt.Sprintf("final selection for %s.%s: %v\n", config.parentType, selection.Name, subSelections))

				// overwrite the selection set for this selection
				selection.SelectionSet = subSelections
			} else {
				ctx.Gateway.logger.Debug("found a scalar")
			}
			// the field is now safe to add to the parents selection set

			// any variables that this field depends on need to be added to the steps list of variables
			for _, variable := range graphql.ExtractVariables(selection.Arguments) {
				config.step.Variables.Add(variable)
			}
			for _, directive := range selection.Directives {
				for _, variable := range graphql.ExtractVariables(directive.Arguments) {
					config.step.Variables.Add(variable)
				}
			}

			// add it to the list
			finalSelection = append(finalSelection, selection)

		case *ast.FragmentSpread:
			// we have to walk down the fragments definition and keep adding to the selection sets and fragment definitions
			// add it to the list
			finalSelection = append(finalSelection, selection)

			// grab the official definition for the fragment.
			// we could have overwritten the definition to fit the local needs of the top level
			// ie if there is a branch off of one that happens mid-fragment.
			defn := config.step.FragmentDefinitions.ForName(selection.Name)
			addDefn := false
			if defn == nil {
				addDefn = true
				defn = config.plan.FragmentDefinitions.ForName(selection.Name)
			}

			// compute the actual selection set for the fragment coming from this location
			subSelection, err := p.extractSelection(ctx, &extractSelectionConfig{
				stepCh:         config.stepCh,
				stepWg:         config.stepWg,
				step:           config.step,
				locations:      config.locations,
				parentLocation: config.parentLocation,
				insertionPoint: config.insertionPoint,
				plan:           config.plan,

				parentType: defn.TypeCondition,
				selection:  defn.SelectionSet,
				// Children should now be wrapped by this fragment and nothing else
				wrapper: ast.SelectionSet{selection},
			})
			if err != nil {
				return nil, err
			}

			// if the step does not have a definition for this fragment
			if addDefn {
				// we're going to leave a different fragment definition behind for this step
				config.step.FragmentDefinitions = append(
					config.step.FragmentDefinitions,
					&ast.FragmentDefinition{
						Name:          selection.Name,
						TypeCondition: defn.TypeCondition,
						Directives:    defn.Directives,
					},
				)
			}

			// we need to make sure that this steps fragment definitions always match our expecatations
			config.step.FragmentDefinitions.ForName(selection.Name).SelectionSet = subSelection

		case *ast.InlineFragment:
			ctx.Gateway.logger.Debug("found an inline fragment. extracting to ", config.insertionPoint, ". Parent insertion", config.insertionPoint)

			newWrapper := make(ast.SelectionSet, len(config.wrapper))
			copy(newWrapper, config.wrapper)
			newWrapper = append(newWrapper, selection)

			// add any possible selections provided by selections
			subSelection, err := p.extractSelection(ctx, &extractSelectionConfig{
				stepCh:         config.stepCh,
				stepWg:         config.stepWg,
				step:           config.step,
				locations:      config.locations,
				parentLocation: config.parentLocation,
				plan:           config.plan,
				insertionPoint: config.insertionPoint,

				parentType: selection.TypeCondition,
				selection:  selection.SelectionSet,
				wrapper:    newWrapper,
			})
			if err != nil {
				return nil, err
			}

			// overwrite the selection set for this selection
			selection.SelectionSet = subSelection

			// for now, just add it to the list
			finalSelection = append(finalSelection, selection)
		}
	}
	// we should have added every field that needs to be added to this list
	return finalSelection, nil
}

func (p *MinQueriesPlanner) wrapSelectionSet(ctx *PlanningContext, config *extractSelectionConfig, locationFragments map[string]ast.FragmentDefinitionList, location string, selectionSet ast.SelectionSet) (ast.SelectionSet, error) {
	ctx.Gateway.logger.Debug("wrapping selection", config.wrapper)

	// pointers required to nest the fragment wrappers
	var selection ast.Selection
	var innerSelection ast.Selection

	for _, wrap := range config.wrapper {
		var newSelection ast.Selection

		switch wrap := wrap.(type) {
		case *ast.InlineFragment:
			// create a new inline fragment
			newSelection = &ast.InlineFragment{
				TypeCondition: wrap.TypeCondition,
				Directives:    wrap.Directives,
			}
		case *ast.FragmentSpread:
			newSelection = &ast.FragmentSpread{
				Name:       wrap.Name,
				Directives: wrap.Directives,
			}

			locationFragments[location] = append(locationFragments[location], &ast.FragmentDefinition{
				Name:          wrap.Name,
				TypeCondition: config.parentType,
			})
		}

		// if this is the first one then use the first object we create as the top level
		if selection == nil {
			selection = newSelection
		} else if sel, ok := innerSelection.(*ast.InlineFragment); ok {
			sel.SelectionSet = ast.SelectionSet{newSelection}
		} else if sel, ok := innerSelection.(*ast.FragmentSpread); ok {
			// look up the definition for the selection in the step
			defn := locationFragments[location].ForName(sel.Name)
			defn.SelectionSet = ast.SelectionSet{newSelection}
		}

		// this is the new inner-most selection
		innerSelection = newSelection
	}

	if sel, ok := innerSelection.(*ast.InlineFragment); ok {
		sel.SelectionSet = selectionSet
	} else if sel, ok := innerSelection.(*ast.FragmentSpread); ok {
		// look up the definition for the selection in the step
		defn := locationFragments[location].ForName(sel.Name)

		// if we couldn't find the definition
		if defn == nil {
			return nil, errors.New("could not find defn")
		}

		// update its selection set
		defn.SelectionSet = selectionSet
	}

	return ast.SelectionSet{selection}, nil
}

// selects one location out of possibleLocations, prioritizing the parent's location and the internal schema
func (p *MinQueriesPlanner) selectLocation(ctx *PlanningContext, fieldName string, possibleLocations []string, config *extractSelectionConfig) string {
	// if this field can only be found in one location
	if len(possibleLocations) == 1 {
		return possibleLocations[0]
	}
	// the field can be found in many locations

	// locations to prioritize first
	initialLocationPriorities := []string{config.parentLocation, internalSchemaLocation}
	priorities := make([]string, len(p.LocationPriorities), len(p.LocationPriorities)+len(initialLocationPriorities))
	copy(priorities, p.LocationPriorities)
	priorities = append(priorities, initialLocationPriorities...)

	for _, priority := range priorities {
		// look to see if the current location is one of the possible locations
		for _, location := range possibleLocations {
			// if the location is the same as the parent
			if location == priority {
				// assign this field to the parents entry
				return priority
			}
		}
	}

	// if we got here then this field can be found in multiple services and none of the top priority locations.
	// for now, just use the first one
	ctx.Gateway.logger.WithFields(LoggerFields{"locations": possibleLocations, "field": fmt.Sprintf("%s.%s", config.parentType, fieldName)}).Debug("Multiple locations available for field, but none have priority; arbitrarily selecting first one")
	return possibleLocations[0]
}

func (p *MinQueriesPlanner) appendNodeTypename(ctx *PlanningContext, config *extractSelectionConfig, locationFields map[string]ast.SelectionSet) error {
	// node.__typename can only appear at this layer, if not, skip processing
	if !isProcessingQueryNodeFields(config) {
		return nil
	}
	// node.__typename field is not like other fields, there isn't a single location p.selectLocation could choose
	// we append this field to all the possible locations, and the backend itself will return approprite responses, the executor will later merge those responses
	// to return one and only one typename
	var nodeTypenameField *ast.Field
	// a list of possible locations that able to resolve node.__typename
	var nodeTypenameLocations []string
	for _, selection := range config.selection {
		switch selection := selection.(type) {
		case *ast.Field:
			// for a node.__typename field under Query operation, p.selectLocation cannot tell its precise location
			// save into nodeTypenameField for later location determination
			if config.parentType == typeNameNode && selection.Name == typenameField && isProcessingQueryNodeFields(config) {
				nodeTypenameField = &ast.Field{
					Name:             selection.Name,
					Alias:            selection.Alias,
					Directives:       selection.Directives,
					Arguments:        selection.Arguments,
					Definition:       selection.Definition,
					ObjectDefinition: selection.ObjectDefinition,
					SelectionSet:     selection.SelectionSet,
				}
			}
		case *ast.FragmentSpread:
			// for a node.__typename field hide inside fragment spread, p.selectLocation cannot tell its precise location
			// save into nodeTypenameField for later location determination
			found, err := findNodeTypenameInFragmentSpread(config, selection.Name)
			if err != nil {
				return err
			}
			if found != nil {
				nodeTypenameField = found
			}
		case *ast.InlineFragment:
			for _, fragmentSelection := range selection.SelectionSet {
				fragmentField, ok := fragmentSelection.(*ast.Field)
				if !ok {
					continue
				}

				// node.__typename field can hide inside a ... on Node inline fragment, e.g.
				//
				//	query($id: ID!) {
				//		node(id: $id) {
				//			... on Node {
				//				__typename
				//			}
				//			... on Foo {
				//				bar { name }
				//			}
				//		}
				//	}
				//
				// like a direct field under node, a hidden __typename field's location can't be determined here, so save it for later execution
				if fragmentField.Name == typenameField && selection.TypeCondition == typeNameNode && isProcessingQueryNodeFields(config) {
					nodeTypenameField = &ast.Field{
						Name:             fragmentField.Name,
						Alias:            fragmentField.Alias,
						Directives:       fragmentField.Directives,
						Arguments:        fragmentField.Arguments,
						Definition:       fragmentField.Definition,
						ObjectDefinition: fragmentField.ObjectDefinition,
						SelectionSet:     fragmentField.SelectionSet,
					}
				}

				// look up the location of the field, a locatio that can resolve given implementation of node interface
				fieldLocations, err := config.locations.URLFor(selection.TypeCondition, fragmentField.Name)
				if err != nil {
					return err
				}

				// respecting parent location priority
				fieldLocation := p.selectLocation(ctx, fragmentField.Name, fieldLocations, config)

				// collect every remote location that can potentially resolve node.__typename into nodeTypenameLocations.
				// that means any location serving a field of a concrete type implementing Node, but not fragments on Node itself.
				// given a schema where Foo and Baz implement Node:
				//
				//	type Foo implements Node { id: ID!, name: String }   # Foo.name is served by url0
				//	type Baz implements Node { id: ID!, name: String }   # Baz.name is served by url1
				//
				//	node(id: $id) {
				//		... on Foo { name }   # Foo implements Node, name is in url0 -> collect url0
				//		... on Baz { name }   # Baz implements Node, name is in url1 -> collect url1
				//		... on Node { id }    # type condition is Node itself -> skip
				//	}
				if selection.TypeCondition != typeNameNode && fieldLocation != internalSchemaLocation {
					// the locations in nodeTypenameLocations must be unique, so skip any location that has already been collected
					if !slices.Contains(nodeTypenameLocations, fieldLocation) {
						nodeTypenameLocations = append(nodeTypenameLocations, fieldLocation)
					}
				}
			}
		}
	}

	// now that every location able to resolve node.__typename is known,
	// add the saved node.__typename field to each location
	for _, typenameLocation := range nodeTypenameLocations {
		// node.__typename written directly, or inside a ... on Node inline fragment, or inside a fragment spread
		if nodeTypenameField != nil {
			locationFields[typenameLocation] = append(locationFields[typenameLocation], nodeTypenameField)
		}
	}
	return nil
}

func findNodeTypenameInFragmentSpread(config *extractSelectionConfig, fragmentName string) (*ast.Field, error) {
	// look up if we already have a definition for this fragment in the step
	defn := config.step.FragmentDefinitions.ForName(fragmentName)

	// if we don't have it
	if defn == nil {
		// look in the operation
		defn = config.plan.FragmentDefinitions.ForName(fragmentName)
		if defn == nil {
			return nil, fmt.Errorf("could not find definition for directive: %s", fragmentName)
		}
	}

	var nodeTypenameField *ast.Field
	for _, fragmentSelection := range defn.SelectionSet {
		switch fragmentSelection := fragmentSelection.(type) {
		case *ast.Field:
			if defn.TypeCondition == typeNameNode && fragmentSelection.Name == typenameField && isProcessingQueryNodeFields(config) {
				nodeTypenameField = &ast.Field{
					Name:             fragmentSelection.Name,
					Alias:            fragmentSelection.Alias,
					Directives:       fragmentSelection.Directives,
					Arguments:        fragmentSelection.Arguments,
					Definition:       fragmentSelection.Definition,
					ObjectDefinition: fragmentSelection.ObjectDefinition,
					SelectionSet:     fragmentSelection.SelectionSet,
				}
			}
		case *ast.FragmentSpread:
			// search recursively, considering an edge case that typename can hide nested defined fragment spreads
			found, err := findNodeTypenameInFragmentSpread(config, fragmentSelection.Name)
			if err != nil {
				return nil, err
			}
			if found != nil {
				nodeTypenameField = found
			}
		}
	}
	return nodeTypenameField, nil
}

// isProcessingQueryNodeFields returns true if the current config.selection is within Query.node, and Query.node is handled by the gateway's own reoslver
// and no nested fields, the config.insertionPoint is as simple as it only contains "node"
func isProcessingQueryNodeFields(config *extractSelectionConfig) bool {
	return config.parentLocation == internalSchemaLocation && len(config.insertionPoint) == 1 && config.insertionPoint[0] == fieldNameNode
}

func (p *MinQueriesPlanner) groupSelectionSet(ctx *PlanningContext, config *extractSelectionConfig) (map[string]ast.SelectionSet, map[string]ast.FragmentDefinitionList, error) {
	locationFields := map[string]ast.SelectionSet{}
	locationFragments := map[string]ast.FragmentDefinitionList{}

	// add node.__typename to every location that can possibly resolve it before grouping other fields
	if err := p.appendNodeTypename(ctx, config, locationFields); err != nil {
		return nil, nil, err
	}

	// split each selection into groups of selection sets to be sent to a single service
	for _, selection := range config.selection {
		// each kind of selection contributes differently to the final selection set
		switch selection := selection.(type) {
		case *ast.Field:
			ctx.Gateway.logger.Debug("Encountered field ", selection.Name)

			field := &ast.Field{
				Name:             selection.Name,
				Alias:            selection.Alias,
				Directives:       selection.Directives,
				Arguments:        selection.Arguments,
				Definition:       selection.Definition,
				ObjectDefinition: selection.ObjectDefinition,
				SelectionSet:     selection.SelectionSet,
			}

			// skip due to node.__typename has already been previously added to its locations by appendNodeTypename
			if config.parentType == typeNameNode && selection.Name == typenameField && isProcessingQueryNodeFields(config) {
				continue
			}

			// look up the location for this field
			possibleLocations, err := config.locations.URLFor(config.parentType, selection.Name)
			if err != nil {
				return nil, nil, err
			}

			location := p.selectLocation(ctx, selection.Name, possibleLocations, config)
			locationFields[location] = append(locationFields[location], field)
		case *ast.FragmentSpread:
			ctx.Gateway.logger.Debug("Encountered fragment spread ", selection.Name)

			// a fragments fields can span multiple services so a single fragment can result in many selections being added
			fragmentLocations := map[string]ast.SelectionSet{}

			// look up if we already have a definition for this fragment in the step
			defn := config.step.FragmentDefinitions.ForName(selection.Name)

			// if we don't have it
			if defn == nil {
				// look in the operation
				defn = config.plan.FragmentDefinitions.ForName(selection.Name)
				if defn == nil {
					return nil, nil, fmt.Errorf("could not find definition for directive: %s", selection.Name)
				}
			}

			// each field in the fragment should be bundled with whats around it (still wrapped in fragment)
			for _, fragmentSelection := range defn.SelectionSet {
				switch fragmentSelection := fragmentSelection.(type) {

				case *ast.Field:
					field := &ast.Field{
						Name:             fragmentSelection.Name,
						Alias:            fragmentSelection.Alias,
						Directives:       fragmentSelection.Directives,
						Arguments:        fragmentSelection.Arguments,
						Definition:       fragmentSelection.Definition,
						ObjectDefinition: fragmentSelection.ObjectDefinition,
						SelectionSet:     fragmentSelection.SelectionSet,
					}

					// skip due to node.__typename has already been previously added to its locations by appendNodeTypename
					if defn.TypeCondition == typeNameNode && field.Name == typenameField && isProcessingQueryNodeFields(config) {
						continue
					}

					// look up the location of the field
					fieldLocations, err := config.locations.URLFor(defn.TypeCondition, field.Name)
					if err != nil {
						return nil, nil, err
					}

					fieldLocation := p.selectLocation(ctx, field.Name, fieldLocations, config)
					fragmentLocations[fieldLocation] = append(fragmentLocations[fieldLocation], field)

				case *ast.FragmentSpread, *ast.InlineFragment:
					// non-field selections will be handled in the next tick
					// add it to the current location so we don't create a new step if its not needed
					fragmentLocations[config.parentLocation] = append(fragmentLocations[config.parentLocation], fragmentSelection)
				}
			}

			// for each bundle under a fragment
			for location, selectionSet := range fragmentLocations {
				// add the fragment spread to the selection set for this location
				locationFields[location] = append(locationFields[location], &ast.FragmentSpread{
					Name:       selection.Name,
					Directives: selection.Directives,
				})

				// since the fragment can only refer to fields in the top level that are at
				// the same location we need to add a new definition of the
				locationFragments[location] = append(locationFragments[location], &ast.FragmentDefinition{
					Name:          selection.Name,
					TypeCondition: defn.TypeCondition,
					SelectionSet:  selectionSet,
				})
			}

		case *ast.InlineFragment:
			ctx.Gateway.logger.Debug("Encountered inline fragment on ", selection.TypeCondition)

			// we need to split the inline fragment into an inline fragment for each location that this cover
			// and then add those inline fragments to the final selection

			fragmentLocations := map[string]ast.SelectionSet{}

			// each field in the fragment should be bundled with whats around it (still wrapped in fragment)
			for _, fragmentSelection := range selection.SelectionSet {
				switch fragmentSelection := fragmentSelection.(type) {
				case *ast.Field:
					// skip due to node.__typename has already been previously added to its locations by appendNodeTypename
					if selection.TypeCondition == typeNameNode && fragmentSelection.Name == typenameField && isProcessingQueryNodeFields(config) {
						continue
					}

					// look up the location of the field
					fieldLocations, err := config.locations.URLFor(selection.TypeCondition, fragmentSelection.Name)
					if err != nil {
						return nil, nil, err
					}

					// add the field to the location, respecting parent location priority
					fieldLocation := p.selectLocation(ctx, fragmentSelection.Name, fieldLocations, config)
					fragmentLocations[fieldLocation] = append(fragmentLocations[fieldLocation], fragmentSelection)

				case *ast.FragmentSpread, *ast.InlineFragment:
					// non-field selections will be handled in the next tick
					// add it to the current location so we don't create a new step if its not needed
					fragmentLocations[config.parentLocation] = append(fragmentLocations[config.parentLocation], fragmentSelection)
				}
			}

			// for each bundle under a fragment
			for location, selectionSet := range fragmentLocations {
				// add the fragment spread to the selection set for this location
				locationFields[location] = append(locationFields[location], &ast.InlineFragment{
					TypeCondition: selection.TypeCondition,
					Directives:    selection.Directives,
					SelectionSet:  selectionSet,
				})
			}
		}
	}

	return locationFields, locationFragments, nil
}

// This plan results in a query that has fields that were not explicitly asked for.
// In order for the executor to know what to filter out of the final reply,
// we have to leave behind paths to objects that need to be scrubbed.
func (p *MinQueriesPlanner) generateScrubFields(plans QueryPlanList, requestSelection ast.SelectionSet) error {
	for _, plan := range plans {
		// the list of fields to scrub in this plan
		fieldsToScrub := map[string][][]string{"id": {}}

		// add all of the plans for the next step along with those from this step
		for _, nextStep := range plan.RootStep.Then {
			// compute the fields that our children have to add
			childScrubs, err := p.generateScrubFieldsWalk(nextStep, requestSelection)
			if err != nil {
				return err
			}

			for field, values := range childScrubs {
				fieldsToScrub[field] = append(fieldsToScrub[field], values...)
			}
		}

		plan.FieldsToScrub = fieldsToScrub
	}

	return nil
}

func (p *MinQueriesPlanner) generateScrubFieldsWalk(step *QueryPlanStep, selection ast.SelectionSet) (map[string][][]string, error) {
	// the acumulator of plans
	acc := map[string][][]string{}

	insertionPoint := step.InsertionPoint
	targetSelection := selection

	// we need to look if this steps insertion point artificially asked for the id
	for _, point := range insertionPoint {
		foundField := false

		// look over the points in the selection
		for _, field := range graphql.SelectedFields(targetSelection) {
			// if the field name is what we expected
			if field.Name == point || field.Alias == point {
				// our next selection set is the fields selection set
				targetSelection = field.SelectionSet

				// we found the field for this point
				foundField = true
				break
			}
		}

		if !foundField {
			return nil, fmt.Errorf("error adding scrub fields: could not find field for point %s", point)
		}
	}

	// look through the selection for a field named id
	naturalID := false
	for _, field := range graphql.SelectedFields(targetSelection) {
		// if the field is for id
		if field.Alias == "id" {
			naturalID = true
		}
	}

	// if the id was not natural and we were going to be inserted somewhere
	if !naturalID && len(insertionPoint) > 0 {
		// we have to add this insertion point to the list places to scrub
		acc["id"] = append(acc["id"], insertionPoint)
	}

	// add all of the plans for the next step along with those from this step
	for _, nextStep := range step.Then {
		// compute the fields that our children have to add
		childScrubs, err := p.generateScrubFieldsWalk(nextStep, selection)
		if err != nil {
			return nil, err
		}

		for id, values := range childScrubs {
			acc[id] = append(acc[id], values...)
		}
	}

	return acc, nil
}

func coreFieldType(source *ast.Field) *ast.Type {
	// if we are looking at a
	return source.Definition.Type
}

// Set is a set
type Set map[string]bool

// Add adds the item to the set
func (set Set) Add(k string) {
	set[k] = true
}

// Remove removes the item from the set
func (set Set) Remove(k string) {
	delete(set, k)
}

// Has returns wether or not the string is in the set
func (set Set) Has(k string) bool {
	_, ok := set[k]

	return ok
}

// GetQueryer returns the queryer that should be used to resolve the plan
func (p *Planner) GetQueryer(ctx *PlanningContext, url string) graphql.Queryer {
	// if we are looking to query the local schema
	if url == internalSchemaLocation {
		return ctx.Gateway
	}

	// if there is a queryer factory defined
	if p.QueryerFactory != nil {
		// use the factory
		return (*p.QueryerFactory)(ctx, url)
	}

	// return the queryer for the url
	return graphql.NewSingleRequestQueryer(url)
}

func plannerBuildQuery(ctx *PlanningContext, operationName, parentType string, variables ast.VariableDefinitionList, selectionSet ast.SelectionSet, fragmentDefinitions ast.FragmentDefinitionList) *ast.QueryDocument {
	ctx.Gateway.logger.Debug("Building Query: \n"+"\tParentType: ", parentType, " ")
	// build up an operation for the query
	operation := &ast.OperationDefinition{
		VariableDefinitions: variables,
		Name:                operationName,
	}

	// assign the right operation
	switch parentType {
	case typeNameMutation:
		operation.Operation = ast.Mutation
	case typeNameSubscription:
		operation.Operation = ast.Subscription
	default:
		operation.Operation = ast.Query
	}

	// if we are querying an operation all we need to do is add the selection set at the root
	if parentType == typeNameQuery || parentType == typeNameMutation || parentType == typeNameSubscription {
		operation.SelectionSet = selectionSet
	} else {
		// if we are not querying the top level then we have to embed the selection set
		// under the node query with the right id as the argument

		// we want the operation to have the equivalent of
		// {
		//	 	node(id: $id) {
		//	 		... on parentType {
		//	 			selection
		//	 		}
		//	 	}
		// }
		if parentType != typeNameNode {
			selectionSet = ast.SelectionSet{
				&ast.InlineFragment{
					TypeCondition: parentType,
					SelectionSet:  selectionSet,
				},
			}
		}
		operation.SelectionSet = ast.SelectionSet{
			&ast.Field{
				Name: fieldNameNode,
				Arguments: ast.ArgumentList{
					&ast.Argument{
						Name: "id",
						Value: &ast.Value{
							Kind: ast.Variable,
							Raw:  "id",
						},
					},
				},
				SelectionSet: selectionSet,
			},
		}

		// if the original query didn't have an id arg we need to add one
		if variables.ForName("id") == nil {
			operation.VariableDefinitions = append(operation.VariableDefinitions, &ast.VariableDefinition{
				Variable: "id",
				Type:     ast.NonNullNamedType("ID", &ast.Position{}),
			})
		}
	}

	// add the operation to a QueryDocument
	return &ast.QueryDocument{
		Operations: ast.OperationList{operation},
		Fragments:  fragmentDefinitions,
	}
}

// MockErrPlanner always returns the provided error. Useful in testing.
type MockErrPlanner struct {
	Err error
}

func (p *MockErrPlanner) Plan(*PlanningContext) (QueryPlanList, error) {
	return nil, p.Err
}

// MockPlanner always returns the provided list of plans. Useful in testing.
type MockPlanner struct {
	Plans QueryPlanList
}

func (p *MockPlanner) Plan(*PlanningContext) (QueryPlanList, error) {
	return p.Plans, nil
}

// QueryPlanList is a list of plans which can be indexed by operation name
type QueryPlanList []*QueryPlan

// ForOperation returns the query plan meant to satisfy the given operation name
func (l QueryPlanList) ForOperation(name string) (*QueryPlan, error) {
	// look over every plan in the list for the operation with the matching name
	for _, plan := range l {
		if plan.Operation.Name == name {
			return plan, nil
		}
	}

	return nil, errors.New("could not find query for operation " + name)
}
