package gateway

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"testing"

	"github.com/nautilus/gateway/internal/execresult"
	"github.com/nautilus/graphql"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/vektah/gqlparser/v2/ast"
)

type roundTripFunc func(req *http.Request) *http.Response

// RoundTrip .
func (f roundTripFunc) RoundTrip(req *http.Request) (*http.Response, error) {
	return f(req), nil
}

func TestExecutor_plansOfOne(t *testing.T) {
	t.Parallel()
	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger: &DefaultLogger{},
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						// this is equivalent to
						// query { values }
						ParentType: typeNameQuery,
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "values",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("String", &ast.Position{}), &ast.Position{}),
								},
							},
						},
						// return a known value we can test against
						Queryer: &graphql.MockSuccessQueryer{
							Value: map[string]interface{}{
								"values": []string{
									"hello",
									"world",
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
	}

	// get the result back
	values, ok := result["values"]
	if !ok {
		t.Errorf("Did not get any values back from the execution")
	}

	// make sure we got the right values back
	assert.Equal(t, []string{"hello", "world"}, values)
}

func TestExecutor_plansWithDependencies(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	// 		user {                   <- from serviceA
	//      	firstName            <- from serviceA
	// 			favoriteCatPhoto {   <- from serviceB
	// 				url              <- from serviceB
	// 			}
	// 		}
	// }

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						// this is equivalent to
						// query { user }
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "user",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("User", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "firstName",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
								},
							},
						},
						// return a known value we can test against
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"user": map[string]interface{}{
								"id":        "1",
								"firstName": "hello",
							},
						}},
						// then we have to ask for the users favorite cat photo and its url
						Then: []*QueryPlanStep{
							{
								ParentType:     "User",
								InsertionPoint: []string{"user"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "favoriteCatPhoto",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "url",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
								Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
									"node": map[string]interface{}{
										"favoriteCatPhoto": map[string]interface{}{
											"url": "hello world",
										},
									},
								}},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	// make sure we got the right values back
	assert.Equal(t, map[string]interface{}{
		"user": map[string]interface{}{
			"id":        "1",
			"firstName": "hello",
			"favoriteCatPhoto": map[string]interface{}{
				"url": "hello world",
			},
		},
	}, result)
}

func TestExecutor_emptyPlansWithDependencies(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	// 		user {                   <- from serviceA
	//      	firstName            <- from serviceA
	// 		}
	// }

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{ // this is equivalent to
						// query { user }
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						// return a known value we can test against
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{}},
						// then we have to ask for the users favorite cat photo and its url
						Then: []*QueryPlanStep{
							{
								ParentType:     typeNameQuery,
								InsertionPoint: []string{},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "user",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
								// return a known value we can test against
								Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
									"user": map[string]interface{}{
										"id":        "1",
										"firstName": "hello",
									},
								}},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	// make sure we got the right values back
	assert.Equal(t, map[string]interface{}{
		"user": map[string]interface{}{
			"id":        "1",
			"firstName": "hello",
		},
	}, result)
}

func TestExecutor_insertIntoFragmentSpread(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	//   photo {								<- Query.services @ serviceA
	//     ... photoFragment
	//     }
	//   }
	// }
	// fragment createdByFragment on Photo {
	//   createdBy {								<- User boundary type
	// 	 	firstName								<- User.firstName @ serviceA
	//   	address 							<- User.address @ serviceB
	//   }
	// }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.createdBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photo",
								Name:  "photo",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("Photo", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name:       "photoFragment",
										Definition: nil,
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photo": map[string]interface{}{
								"createdBy": map[string]interface{}{
									"firstName": "John",
									"id":        "1",
								},
							},
						}},
						FragmentDefinitions: ast.FragmentDefinitionList{
							&ast.FragmentDefinition{
								Name:          "photoFragment",
								TypeCondition: "Photo",
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "createdBy",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photo", "createdBy"}, // photo is the query name here
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name: "photoFragment",
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Equal(t, map[string]interface{}{"id": "1"}, input.Variables)
										// make sure that we got the right variable inputs
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": "addressValue",
											},
										}, nil
									},
								),
								FragmentDefinitions: ast.FragmentDefinitionList{
									&ast.FragmentDefinition{
										Name:          "photoFragment",
										TypeCondition: "User",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name:  "address",
												Alias: "address",
												Definition: &ast.FieldDefinition{
													Name: "address",
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photo": map[string]interface{}{
			"createdBy": map[string]interface{}{
				"id":        "1",
				"firstName": "John",
				"address":   "addressValue",
			},
		},
	}, result)
}

func TestExecutor_insertIntoListFragmentSpreads(t *testing.T) {
	t.Parallel()
	// {
	// 	photos {								<-- Query.services @ serviceA, list
	// 	  ...photosFragment
	// 	}
	//   }
	//   fragment photosFragment on Photo {
	// 	createdBy {
	// 	  firstName								<-- User.firstName @ serviceA
	// 	  address								<-- User.address @ serviceB
	// 	  }
	//   }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.createdBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photos",
								Name:  "photos",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name:       "photosFragment",
										Definition: nil,
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photos": []interface{}{
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "John",
										"id":        "1",
									},
								},
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "Jane",
										"id":        "2",
									},
								},
							},
						}},
						FragmentDefinitions: ast.FragmentDefinitionList{
							&ast.FragmentDefinition{
								Name:          "photosFragment",
								TypeCondition: "Photo",
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "createdBy",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photos", "createdBy"}, // photo is the query name here
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name: "photosFragment",
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Contains(t, []interface{}{"1", "2"}, input.Variables["id"])
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": fmt.Sprintf("address-%s", input.Variables["id"]),
											},
										}, nil
									},
								),
								FragmentDefinitions: ast.FragmentDefinitionList{
									&ast.FragmentDefinition{
										Name:          "photosFragment",
										TypeCondition: "User",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name:  "address",
												Alias: "address",
												Definition: &ast.FieldDefinition{
													Name: "address",
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photos": []interface{}{
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "1",
					"firstName": "John",
					"address":   "address-1",
				},
			},
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "2",
					"firstName": "Jane",
					"address":   "address-2",
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoAliasedListFragmentSpreads(t *testing.T) {
	t.Parallel()
	//  {
	//    gallery: photos{                       # <-- Query.photos @ serviceA, list
	//      ...photosFragment
	//    }
	//  }
	//  fragment photosFragment on Photo {
	//    createdBy {
	//      firstName                            # <-- User.firstName @ serviceA
	//      address                              # <-- User.address @ serviceB
	//    }
	//  }

	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.createdBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "gallery",
								Name:  "photos",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name:       "photosFragment",
										Definition: nil,
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"gallery": []interface{}{
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "John",
										"id":        "1",
									},
								},
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "Jane",
										"id":        "2",
									},
								},
							},
						}},
						FragmentDefinitions: ast.FragmentDefinitionList{
							&ast.FragmentDefinition{
								Name:          "photosFragment",
								TypeCondition: "Photo",
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "createdBy",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"gallery", "createdBy"}, // photo is the query name here, but gallery is the alias
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name: "photosFragment",
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Contains(t, []interface{}{"1", "2"}, input.Variables["id"])
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": fmt.Sprintf("address-%s", input.Variables["id"]),
											},
										}, nil
									},
								),
								FragmentDefinitions: ast.FragmentDefinitionList{
									&ast.FragmentDefinition{
										Name:          "photosFragment",
										TypeCondition: "User",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name:  "address",
												Alias: "address",
												Definition: &ast.FieldDefinition{
													Name: "address",
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"gallery": []interface{}{
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "1",
					"firstName": "John",
					"address":   "address-1",
				},
			},
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "2",
					"firstName": "Jane",
					"address":   "address-2",
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoFragmentSpreadLists(t *testing.T) {
	t.Parallel()
	// {
	// 	photo {								<-- Query.services @ serviceA
	// 	  ...photoFragment
	// 	}
	//   }
	//   fragment photoFragment on Photo {
	// 	viewedBy {								<-- list
	// 	  firstName								<-- User.firstName @ serviceA
	// 	  address								<-- User.address @ serviceB
	// 	}
	//   }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.viewedBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photo",
								Name:  "photo",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("Photo", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name:       "photoFragment",
										Definition: nil,
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photo": map[string]interface{}{
								"viewedBy": []interface{}{
									map[string]interface{}{
										"firstName": "John",
										"id":        "1",
									},
									map[string]interface{}{
										"firstName": "Jane",
										"id":        "2",
									},
								},
							},
						}},
						FragmentDefinitions: ast.FragmentDefinitionList{
							&ast.FragmentDefinition{
								Name:          "photoFragment",
								TypeCondition: "Photo",
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "viewedBy",
										Definition: &ast.FieldDefinition{
											Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photo", "viewedBy"},
								SelectionSet: ast.SelectionSet{
									&ast.FragmentSpread{
										Name: "photoFragment",
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Contains(t, []interface{}{"1", "2"}, input.Variables["id"])
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": fmt.Sprintf("address-%s", input.Variables["id"]),
											},
										}, nil
									},
								),
								FragmentDefinitions: ast.FragmentDefinitionList{
									&ast.FragmentDefinition{
										Name:          "photoFragment",
										TypeCondition: "User",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name:  "address",
												Alias: "address",
												Definition: &ast.FieldDefinition{
													Name: "address",
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photo": map[string]interface{}{
			"viewedBy": []interface{}{
				map[string]interface{}{
					"firstName": "John",
					"id":        "1",
					"address":   "address-1",
				},
				map[string]interface{}{
					"firstName": "Jane",
					"id":        "2",
					"address":   "address-2",
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoInlineFragment(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	//   photo {								<- Query.services @ serviceA
	//     ... on Photo {
	// 			createdBy {
	// 				firstName					<- User.firstName @ serviceA
	// 				address						<- User.address @ serviceB
	// 			}
	// 	   }
	//  }
	// }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.createdBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photo",
								Name:  "photo",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("Photo", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.InlineFragment{
										TypeCondition: "Photo",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "createdBy",
												Definition: &ast.FieldDefinition{
													Name: "createdBy",
													Type: ast.NamedType("User", &ast.Position{}),
												},
												SelectionSet: ast.SelectionSet{
													&ast.Field{
														Name: "firstName",
														Definition: &ast.FieldDefinition{
															Name: "firstName",
															Type: ast.NamedType("String", &ast.Position{}),
														},
													},
												},
											},
										},
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photo": map[string]interface{}{
								"createdBy": map[string]interface{}{
									"firstName": "John",
									"id":        "1",
								},
							},
						}},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photo", "createdBy"}, // photo is the query name here
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "address",
										Definition: &ast.FieldDefinition{
											Name: "address",
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Equal(t, map[string]interface{}{"id": "1"}, input.Variables)
										// make sure that we got the right variable inputs
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": "addressValue",
											},
										}, nil
									},
								),
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photo": map[string]interface{}{
			"createdBy": map[string]interface{}{
				"id":        "1",
				"firstName": "John",
				"address":   "addressValue",
			},
		},
	}, result)
}

func TestExecutor_insertIntoListInlineFragments(t *testing.T) {
	t.Parallel()
	// {
	// 	photos {								<-- Query.services @ serviceA, list
	// 	  ... on Photo {
	// 		createdBy {
	// 	  	  firstName								<-- User.firstName @ serviceA
	// 	  	  address								<-- User.address @ serviceB
	// 	    }
	// 	   }
	//  }
	// }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.createdBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photos",
								Name:  "photos",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.InlineFragment{
										TypeCondition: "Photo",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "createdBy",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("User", &ast.Position{}),
												},
												SelectionSet: ast.SelectionSet{
													&ast.Field{
														Name: "firstName",
														Definition: &ast.FieldDefinition{
															Type: ast.NamedType("String", &ast.Position{}),
														},
													},
												},
											},
										},
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photos": []interface{}{
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "John",
										"id":        "1",
									},
								},
								map[string]interface{}{
									"createdBy": map[string]interface{}{
										"firstName": "Jane",
										"id":        "2",
									},
								},
							},
						}},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photos", "createdBy"}, // photo is the query name here
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "address",
										Definition: &ast.FieldDefinition{
											Name: "address",
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Contains(t, []interface{}{"1", "2"}, input.Variables["id"])
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": fmt.Sprintf("address-%s", input.Variables["id"]),
											},
										}, nil
									},
								),
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photos": []interface{}{
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "1",
					"firstName": "John",
					"address":   "address-1",
				},
			},
			map[string]interface{}{
				"createdBy": map[string]interface{}{
					"id":        "2",
					"firstName": "Jane",
					"address":   "address-2",
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoInlineFragmentsList(t *testing.T) {
	t.Parallel()
	// {
	// 	photo {								<-- Query.services @ serviceA
	// 	  ... on Photo {
	//       viewedBy {						<-- list
	//          firstName					<-- User.firstName @ serviceA
	//          address						<-- User.address @ serviceB
	//       }
	//    }
	// 	}
	// }
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					// a query to satisfy photo.viewedBy.firstName
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Alias: "photo",
								Name:  "photo",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("Photo", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.InlineFragment{
										TypeCondition: "Photo",
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "viewedBy",
												Definition: &ast.FieldDefinition{
													Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
												},
												SelectionSet: ast.SelectionSet{
													&ast.Field{
														Name: "firstName",
														Definition: &ast.FieldDefinition{
															Type: ast.NamedType("String", &ast.Position{}),
														},
													},
												},
											},
										},
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"photo": map[string]interface{}{
								"viewedBy": []interface{}{
									map[string]interface{}{
										"firstName": "John",
										"id":        "1",
									},
									map[string]interface{}{
										"firstName": "Jane",
										"id":        "2",
									},
								},
							},
						}},
						Then: []*QueryPlanStep{
							// a query to satisfy User.address
							{
								ParentType:     "User",
								InsertionPoint: []string{"photo", "viewedBy"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "address",
										Definition: &ast.FieldDefinition{
											Name: "address",
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
								},
								Queryer: graphql.QueryerFunc(
									func(input *graphql.QueryInput) (interface{}, error) {
										assert.Contains(t, []interface{}{"1", "2"}, input.Variables["id"])
										return map[string]interface{}{
											"node": map[string]interface{}{
												"address": fmt.Sprintf("address-%s", input.Variables["id"]),
											},
										}, nil
									},
								),
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error execluting plan: %v", err.Error())
		return
	}
	assert.Equal(t, map[string]interface{}{
		"photo": map[string]interface{}{
			"viewedBy": []interface{}{
				map[string]interface{}{
					"firstName": "John",
					"id":        "1",
					"address":   "address-1",
				},
				map[string]interface{}{
					"firstName": "Jane",
					"id":        "2",
					"address":   "address-2",
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoLists(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	// 		users {                  	<- Query.services @ serviceA
	//      	firstName
	//          friends {				<- list
	//              firstName
	//              photoGallery {   	<- list, User.photoGallery @ serviceB
	// 			    	url
	// 					followers { .   <- list
	//                  	firstName	<- User.firstName @ serviceA
	//                  }
	// 			    }
	//          }
	// 		}
	// }

	// values to test against
	photoGalleryURL := "photoGalleryURL"
	followerName := "John"

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "users",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "firstName",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
									&ast.Field{
										Name: "friends",
										Definition: &ast.FieldDefinition{
											Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
												Name: "firstName",
											},
										},
									},
								},
							},
						},
						// planner will actually leave behind a queryer that hits service A
						// for testing we can just return a known value
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"users": []interface{}{
								map[string]interface{}{
									"firstName": "hello",
									"friends": []interface{}{
										map[string]interface{}{
											"firstName": "John",
											"id":        "1",
										},
										map[string]interface{}{
											"firstName": "Jacob",
											"id":        "2",
										},
									},
								},
								map[string]interface{}{
									"firstName": "goodbye",
									"friends": []interface{}{
										map[string]interface{}{
											"firstName": "Jingleheymer",
											"id":        "3",
										},
										map[string]interface{}{
											"firstName": "Schmidt",
											"id":        "4",
										},
									},
								},
							},
						}},
						// then we have to ask for the users photo gallery
						Then: []*QueryPlanStep{
							// a query to satisfy User.photoGallery
							{
								ParentType:     "User",
								InsertionPoint: []string{"users", "friends"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "photoGallery",
										Definition: &ast.FieldDefinition{
											Type: ast.ListType(ast.NamedType("CatPhoto", &ast.Position{}), &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "url",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
											&ast.Field{
												Name: "followers",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("User", &ast.Position{}),
												},
												SelectionSet: ast.SelectionSet{},
											},
										},
									},
								},
								// planner will actually leave behind a queryer that hits service B
								// for testing we can just return a known value
								Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
									"node": map[string]interface{}{
										"photoGallery": []interface{}{
											map[string]interface{}{
												"url": photoGalleryURL,
												"followers": []interface{}{
													map[string]interface{}{
														"id": "1",
													},
												},
											},
										},
									},
								}},
								Then: []*QueryPlanStep{
									// a query to satisfy User.firstName
									{
										ParentType:     "User",
										InsertionPoint: []string{"users", "friends", "photoGallery", "followers"},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
										// planner will actually leave behind a queryer that hits service B
										// for testing we can just return a known value
										Queryer: graphql.QueryerFunc(
											func(input *graphql.QueryInput) (interface{}, error) {
												// make sure that we got the right variable inputs
												assert.Equal(t, map[string]interface{}{"id": "1"}, input.Variables)

												// return the payload
												return map[string]interface{}{
													"node": map[string]interface{}{
														"firstName": followerName,
													},
												}, nil
											},
										),
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	// atm the mock queryer always returns the same value so we will end up with
	// the same User.favoritePhoto and User.photoGallery
	assert.Equal(t, map[string]interface{}{
		"users": []interface{}{
			map[string]interface{}{
				"firstName": "hello",
				"friends": []interface{}{
					map[string]interface{}{
						"firstName": "John",
						"id":        "1",
						"photoGallery": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"followers": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
					map[string]interface{}{
						"firstName": "Jacob",
						"id":        "2",
						"photoGallery": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"followers": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
				},
			},
			map[string]interface{}{
				"firstName": "goodbye",
				"friends": []interface{}{
					map[string]interface{}{
						"firstName": "Jingleheymer",
						"id":        "3",
						"photoGallery": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"followers": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
					map[string]interface{}{
						"firstName": "Schmidt",
						"id":        "4",
						"photoGallery": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"followers": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
				},
			},
		},
	}, result)
}

func TestExecutor_insertIntoAliasedLists(t *testing.T) {
	t.Parallel()
	// the query we want to execute is
	// {
	//   users {                         # <- Query.users @ serviceA
	//     firstName
	//     mates: friends {              # <- list
	//       firstName
	//       collection: photoGallery {  # <- list, User.photoGallery @ serviceB
	//         url
	//         fellows: followers {      # <- list
	//           firstName               # <- User.firstName @ serviceA
	//         }
	//       }
	//     }
	//   }
	// }

	// values to test against
	photoGalleryURL := "photoGalleryURL"
	followerName := "John"

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "users",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "firstName",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
									&ast.Field{
										Alias: "mates",
										Name:  "friends",
										Definition: &ast.FieldDefinition{
											Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
												Name: "firstName",
											},
										},
									},
								},
							},
						},
						// planner will actually leave behind a queryer that hits service A
						// for testing we can just return a known value
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
							"users": []interface{}{
								map[string]interface{}{
									"firstName": "hello",
									"mates": []interface{}{
										map[string]interface{}{
											"firstName": "John",
											"id":        "1",
										},
										map[string]interface{}{
											"firstName": "Jacob",
											"id":        "2",
										},
									},
								},
								map[string]interface{}{
									"firstName": "goodbye",
									"mates": []interface{}{
										map[string]interface{}{
											"firstName": "Jingleheymer",
											"id":        "3",
										},
										map[string]interface{}{
											"firstName": "Schmidt",
											"id":        "4",
										},
									},
								},
							},
						}},
						// then we have to ask for the users photo gallery
						Then: []*QueryPlanStep{
							// a query to satisfy User.photoGallery
							{
								ParentType:     "User",
								InsertionPoint: []string{"users", "mates"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Alias: "collection",
										Name:  "photoGallery",
										Definition: &ast.FieldDefinition{
											Type: ast.ListType(ast.NamedType("CatPhoto", &ast.Position{}), &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "url",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
											&ast.Field{
												Alias: "fellows",
												Name:  "followers",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("User", &ast.Position{}),
												},
												SelectionSet: ast.SelectionSet{},
											},
										},
									},
								},
								// planner will actually leave behind a queryer that hits service B
								// for testing we can just return a known value
								Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
									"node": map[string]interface{}{
										"collection": []interface{}{
											map[string]interface{}{
												"url": photoGalleryURL,
												"fellows": []interface{}{
													map[string]interface{}{
														"id": "1",
													},
												},
											},
										},
									},
								}},
								Then: []*QueryPlanStep{
									// a query to satisfy User.firstName
									{
										ParentType:     "User",
										InsertionPoint: []string{"users", "mates", "collection", "fellows"},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "firstName",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
										// planner will actually leave behind a queryer that hits service B
										// for testing we can just return a known value
										Queryer: graphql.QueryerFunc(
											func(input *graphql.QueryInput) (interface{}, error) {
												// make sure that we got the right variable inputs
												assert.Equal(t, map[string]interface{}{"id": "1"}, input.Variables)

												// return the payload
												return map[string]interface{}{
													"node": map[string]interface{}{
														"firstName": followerName,
													},
												}, nil
											},
										),
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	// atm the mock queryer always returns the same value so we will end up with
	// the same User.favoritePhoto and User.photoGallery
	assert.Equal(t, map[string]interface{}{
		"users": []interface{}{
			map[string]interface{}{
				"firstName": "hello",
				"mates": []interface{}{
					map[string]interface{}{
						"firstName": "John",
						"id":        "1",
						"collection": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"fellows": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
					map[string]interface{}{
						"firstName": "Jacob",
						"id":        "2",
						"collection": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"fellows": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
				},
			},
			map[string]interface{}{
				"firstName": "goodbye",
				"mates": []interface{}{
					map[string]interface{}{
						"firstName": "Jingleheymer",
						"id":        "3",
						"collection": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"fellows": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
					map[string]interface{}{
						"firstName": "Schmidt",
						"id":        "4",
						"collection": []interface{}{
							map[string]interface{}{
								"url": photoGalleryURL,
								"fellows": []interface{}{
									map[string]interface{}{
										"id":        "1",
										"firstName": followerName,
									},
								},
							},
						},
					},
				},
			},
		},
	}, result)
}

func TestExecutor_multipleErrors(t *testing.T) {
	t.Parallel()
	// an executor should return a list of every error that it encounters while executing the plan

	// build a query plan that the executor will follow
	_, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						// this is equivalent to
						// query { values }
						ParentType: typeNameQuery,
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "values",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("String", &ast.Position{}), &ast.Position{}),
								},
							},
						},
						// return a known value we can test against
						Queryer: graphql.QueryerFunc(
							func(*graphql.QueryInput) (interface{}, error) {
								return map[string]interface{}{"data": map[string]interface{}{}}, errors.New("message")
							},
						),
					},
					{
						// this is equivalent to
						// query { values }
						ParentType: typeNameQuery,
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "values",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("String", &ast.Position{}), &ast.Position{}),
								},
							},
						},
						// return a known value we can test against
						Queryer: graphql.QueryerFunc(
							func(*graphql.QueryInput) (interface{}, error) {
								return map[string]interface{}{"data": map[string]interface{}{}}, graphql.ErrorList{errors.New("message"), errors.New("message")}
							},
						),
					},
				},
			},
		},
	})
	if err == nil {
		t.Errorf("Did not encounter error executing plan")
		return
	}

	// since 3 errors were thrown we need to make sure we actually received an error list
	var list graphql.ErrorList
	if !errors.As(err, &list) {
		t.Error("Error was not an error list")
		return
	}

	if !assert.Len(t, list, 3, "Error list did not have 3 items") {
		return
	}
}

func TestExecutor_includeIf(t *testing.T) {
	t.Parallel()

	// the query we want to execute is
	// {
	// 		user @include(if: false) {   <- from serviceA
	// 			favoriteCatPhoto {   	 <- from serviceB
	// 				url              	 <- from serviceB
	// 			}
	// 		}
	// }

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						// this is equivalent to
						// query { user }
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "user",
								Definition: &ast.FieldDefinition{
									Type: ast.NamedType("User", &ast.Position{}),
								},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "firstName",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("String", &ast.Position{}),
										},
									},
								},
								Directives: ast.DirectiveList{
									&ast.Directive{
										Name: "include",
										Arguments: ast.ArgumentList{
											&ast.Argument{
												Name: "if",
												Value: &ast.Value{
													Kind: ast.BooleanValue,
													Raw:  "true",
												},
											},
										},
									},
								},
							},
						},
						// return a known value we can test against
						Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{}},
						// then we have to ask for the users favorite cat photo and its url
						Then: []*QueryPlanStep{
							{
								ParentType:     "User",
								InsertionPoint: []string{"user"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name: "favoriteCatPhoto",
										Definition: &ast.FieldDefinition{
											Type: ast.NamedType("User", &ast.Position{}),
										},
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name: "url",
												Definition: &ast.FieldDefinition{
													Type: ast.NamedType("String", &ast.Position{}),
												},
											},
										},
									},
								},
								Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
									"node": map[string]interface{}{
										"favoriteCatPhoto": map[string]interface{}{
											"url": "hello world",
										},
									},
								}},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	assert.Equal(t, map[string]interface{}{}, result)
}

func TestExecutor_appliesRequestMiddlewares(t *testing.T) {
	t.Parallel()
	schema, _ := graphql.LoadSchema(
		`
			type Query {
				allUsers: [String!]!
			}
		`,
	)

	remoteSchema := &graphql.RemoteSchema{
		Schema: schema,
		URL:    "hello",
	}

	// the middleware to apply
	called := false
	middleware := RequestMiddleware(func(*http.Request) error {
		called = true
		return nil
	})

	// in order to execute the request middleware we need to be dealing with a network queryer
	// which means we need to fake out the http client
	httpClient := &http.Client{
		Transport: roundTripFunc(func(*http.Request) *http.Response {
			// serialize the json we want to send back
			result, _ := json.Marshal(map[string]interface{}{
				"allUsers": []string{
					"John Jacob",
					"Jinglehymer Schmidt",
				},
			})

			return &http.Response{
				StatusCode: 200,
				// Send response to be tested
				Body: io.NopCloser(bytes.NewBuffer(result)),
				// Must be set to non-nil value or it panics
				Header: make(http.Header),
			}
		}),
	}

	// we need a planner that will leave behind a simple plan
	planner := &MockPlanner{
		QueryPlanList{
			{
				Operation: &ast.OperationDefinition{
					Operation: ast.Query,
				},
				RootStep: &QueryPlanStep{
					Then: []*QueryPlanStep{
						{
							// this is equivalent to
							// query { values }
							ParentType: typeNameQuery,
							SelectionSet: ast.SelectionSet{
								&ast.Field{
									Name: "values",
									Definition: &ast.FieldDefinition{
										Type: ast.ListType(ast.NamedType("String", &ast.Position{}), &ast.Position{}),
									},
								},
							},
							QueryDocument: &ast.QueryDocument{
								Operations: ast.OperationList{
									{
										Operation: typeNameQuery,
									},
								},
							},
							QueryString: `hello`,
							// return a known value we can test against
							Queryer: graphql.NewSingleRequestQueryer("hello").WithHTTPClient(httpClient),
						},
					},
				},
			},
		},
	}

	// create a gateway with the Middleware
	gateway, err := New([]*graphql.RemoteSchema{remoteSchema}, WithMiddlewares(middleware), WithPlanner(planner))
	if err != nil {
		t.Error(err.Error())
		return
	}

	reqCtx := &RequestContext{
		Context: context.Background(),
		Query:   "{ values }",
	}
	plan, _ := gateway.GetPlans(reqCtx)

	// execute any think
	_, err = gateway.Execute(reqCtx, plan)
	assert.NoError(t, err)

	// make sure we called the middleware
	assert.True(t, called, "Did not call middleware")
}

func TestExecutor_threadsVariables(t *testing.T) {
	t.Parallel()
	// the variables we'll be threading through
	fullVariables := map[string]interface{}{
		"hello":   "world",
		"goodbye": "moon",
	}

	// the precompiled query document coming in
	fullVariableDefs := ast.VariableDefinitionList{
		&ast.VariableDefinition{
			Variable: "hello",
			Type:     ast.NamedType("ID", &ast.Position{}),
		},
		&ast.VariableDefinition{
			Variable: "goodbye",
			Type:     ast.NamedType("ID", &ast.Position{}),
		},
	}

	// build a query plan that the executor will follow
	_, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Variables:      fullVariables,
		Plan: &QueryPlan{
			Operation: &ast.OperationDefinition{
				Operation:           ast.Query,
				Name:                "hoopla",
				VariableDefinitions: fullVariableDefs,
			},
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						// this is equivalent to
						// query { values }
						ParentType: typeNameQuery,
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name: "values",
								Definition: &ast.FieldDefinition{
									Type: ast.ListType(ast.NamedType("String", &ast.Position{}), &ast.Position{}),
								},
							},
						},
						QueryDocument: &ast.QueryDocument{
							Operations: ast.OperationList{
								{
									Operation:           typeNameQuery,
									VariableDefinitions: ast.VariableDefinitionList{fullVariableDefs[0]},
								},
							},
						},
						QueryString: `hello`,
						Variables:   Set{"hello": true},
						// return a known value we can test against
						Queryer: graphql.QueryerFunc(
							func(input *graphql.QueryInput) (interface{}, error) {
								// make sure that we got the right variable inputs
								assert.Equal(t, map[string]interface{}{"hello": "world"}, input.Variables)
								// and definitions
								assert.Equal(t, ast.VariableDefinitionList{fullVariableDefs[0]}, input.QueryDocument.Operations[0].VariableDefinitions)
								assert.Equal(t, "hello", input.Query)
								assert.Equal(t, "hoopla", input.OperationName)

								return map[string]interface{}{"values": []string{"world"}}, nil
							},
						),
					},
				},
			},
		},
	})
	if err != nil {
		t.Error(err.Error())
	}
}

func TestFindInsertionPoint_rootList(t *testing.T) {
	t.Parallel()
	// in this example, the step before would have just resolved (need to be inserted at)
	// ["users", "photoGallery"]. There would be an id field underneath each photo in the list
	// of users.photoGallery

	// we want the list of insertion points that point to
	planInsertionPoint := []string{"users", "photoGallery", "likedBy"}

	// pretend we are in the middle of stitching a larger object
	startingPoint := [][]string{}

	// there are 6 total insertion points in this example
	finalInsertionPoint := [][]string{
		// photo 0 is liked by 2 users
		{"users:0", "photoGallery:0", "likedBy:0#1"},
		{"users:0", "photoGallery:0", "likedBy:1#2"},
		// photo 1 is liked by 3 users
		{"users:0", "photoGallery:1", "likedBy:0#3"},
		{"users:0", "photoGallery:1", "likedBy:1#4"},
		{"users:0", "photoGallery:1", "likedBy:2#5"},
		// photo 2 is liked by 1 user
		{"users:0", "photoGallery:2", "likedBy:0#6"},
	}

	// the selection we're going to make
	stepSelectionSet := ast.SelectionSet{
		&ast.Field{
			Name: "users",
			Definition: &ast.FieldDefinition{
				Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
			},
			SelectionSet: ast.SelectionSet{
				&ast.Field{
					Name: "photoGallery",
					Definition: &ast.FieldDefinition{
						Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
					},
					SelectionSet: ast.SelectionSet{
						&ast.Field{
							Name: "likedBy",
							Definition: &ast.FieldDefinition{
								Type: ast.ListType(ast.NamedType("User", &ast.Position{}), &ast.Position{}),
							},
							SelectionSet: ast.SelectionSet{
								&ast.Field{
									Name: "totalLikes",
									Definition: &ast.FieldDefinition{
										Type: ast.NamedType("Int", &ast.Position{}),
									},
								},
								&ast.Field{
									Name: "id",
									Definition: &ast.FieldDefinition{
										Type: ast.NamedType("ID", &ast.Position{}),
									},
								},
							},
						},
					},
				},
			},
		},
	}

	// the result of the step
	result := execresult.NewObjectFromMap(map[string]interface{}{
		"users": []interface{}{
			map[string]interface{}{
				"photoGallery": []interface{}{
					map[string]interface{}{
						"likedBy": []interface{}{
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "1",
							},
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "2",
							},
						},
					},
					map[string]interface{}{
						"likedBy": []interface{}{
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "3",
							},
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "4",
							},
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "5",
							},
						},
					},
					map[string]interface{}{
						"likedBy": []interface{}{
							map[string]interface{}{
								"totalLikes": 10,
								"id":         "6",
							},
						},
					},
					map[string]interface{}{
						"likedBy": []interface{}{},
					},
				},
			},
		},
	})

	generatedPoint, missingIDPoints, err := executorFindInsertionPoints(&ExecutionContext{logger: &DefaultLogger{}}, planInsertionPoint, stepSelectionSet, result, startingPoint, nil)
	if err != nil {
		t.Error(t, err)
		return
	}

	assert.Equal(t, finalInsertionPoint, generatedPoint)
	assert.Empty(t, missingIDPoints)
}

func TestFindObject(t *testing.T) {
	t.Parallel()
	// create an object we want to extract
	source := execresult.NewObjectFromMap(map[string]interface{}{
		"hello": []interface{}{
			map[string]interface{}{
				"firstName": "0",
				"friends": []interface{}{
					map[string]interface{}{
						"firstName": "2",
						"friends": []interface{}{
							map[string]interface{}{
								"firstName": "Hello1",
							},
						},
					},
					map[string]interface{}{
						"firstName": "3",
						"friends": []interface{}{
							map[string]interface{}{
								"firstName": "Hello2",
							},
						},
					},
				},
			},
			map[string]interface{}{
				"firstName": "4",
				"friends": []interface{}{
					map[string]interface{}{
						"firstName": "5",
						"friends": []interface{}{
							map[string]interface{}{
								"firstName": "Hello3",
							},
						},
					},
					map[string]interface{}{
						"firstName": "6",
						"friends": []interface{}{
							map[string]interface{}{
								"firstName": "Hello4",
							},
						},
					},
				},
			},
		},
	})

	value, err := executorExtractValue(&ExecutionContext{logger: &DefaultLogger{}}, source, []string{"hello:0", "friends:1", "friends:0"})
	if err != nil {
		t.Error(err.Error())
		return
	}

	assert.Equal(t, map[string]interface{}{
		"firstName": "Hello2",
	}, value.ToMap())
}

func TestFindNull(t *testing.T) {
	t.Parallel()
	// create an object we want to extract
	source := execresult.NewObjectFromMap(map[string]any{
		"foo": map[string]any{
			"bar": nil,
		},
	})

	value, err := executorExtractValue(&ExecutionContext{logger: &DefaultLogger{}}, source, []string{"foo", "bar"})
	require.NoError(t, err)

	weakObj := execresult.NewObject()
	weakObj.SetWeak()
	assert.Equal(t, weakObj, value)
	assert.Equal(t, map[string]any(nil), value.ToMap())
}

func TestExecutorInsertObject_insertObjectValues(t *testing.T) {
	t.Parallel()
	// the object to mutate
	source := execresult.NewObject()

	// the object to insert
	inserted := map[string]interface{}{"hello": "world"}
	insertedObj := execresult.NewObjectFromMap(inserted)

	// insert the string deeeeep down
	err := executorInsertObject(&ExecutionContext{logger: &DefaultLogger{}}, source, []string{"hello:5#1", "message", "body:2"}, insertedObj)
	if err != nil {
		t.Error(err)
		return
	}

	// there should be a list under the key "hello"
	list, ok := source.GetList("hello")
	if !ok {
		t.Error("Did not add root list")
		return
	}

	if list.Length() != 6 {
		t.Errorf("Root list did not have enough entries.")
		assert.Equal(t, 6, list.Length())
		return
	}

	entry, ok := list.GetObjectAtIndex(5)
	if !ok {
		t.Error("6th entry wasn't an object")
		return
	}

	// the object we care about is index 5
	message, ok := entry.GetObject("message")
	if message == nil || !ok {
		t.Error("Did not add message to object")
		return
	}

	// there should be a list under it called body
	bodies, ok := message.GetList("body")
	if !ok {
		t.Error("Did not add body list")
		return
	}

	if bodies.Length() != 3 {
		t.Error("bodies list did not have enough entries")
		return
	}
	body, ok := bodies.GetObjectAtIndex(2)
	if !ok {
		t.Error("Body was not an object")
		return
	}

	// make sure that the value is what we expect
	assert.Equal(t, inserted, body.ToMap())
}

func TestExecutorInsertObject_insertListElements(t *testing.T) {
	t.Parallel()
	// the object to mutate
	source := execresult.NewObject()

	// the object to insert
	inserted := map[string]interface{}{
		"hello": "world",
	}
	insertedObj := execresult.NewObjectFromMap(inserted)

	// insert the object deeeeep down
	err := executorInsertObject(&ExecutionContext{logger: &DefaultLogger{}}, source, []string{"hello", "objects:5"}, insertedObj)
	if err != nil {
		t.Error(err)
		return
	}

	// there should be an object under the key "hello"
	root, ok := source.GetObject("hello")
	if !ok {
		t.Error("Did not add root entry")
		return
	}

	list, ok := root.GetList("objects")
	if !ok {
		t.Error("did not add objects list")
		return
	}

	if list.Length() != 6 {
		t.Errorf("Root list did not have enough entries.")
		assert.Equal(t, 6, list.Length())
		return
	}

	// make sure that the value is what we expect
	actualInserted, _ := list.GetObjectAtIndex(5)
	assert.Equal(t, inserted, actualInserted.ToMap())
}

func TestExecutorGetPointData(t *testing.T) {
	t.Parallel()
	table := []struct {
		point string
		data  *extractorPointData
	}{
		{"foo:2", &extractorPointData{Field: "foo", Index: 2, ID: ""}},
		{"foo#3", &extractorPointData{Field: "foo", Index: -1, ID: "3"}},
		{"foo:2#3", &extractorPointData{Field: "foo", Index: 2, ID: "3"}},
		{"foo#Thing:1337", &extractorPointData{Field: "foo", Index: -1, ID: "Thing:1337"}},
		{"foo:2#Thing:1337", &extractorPointData{Field: "foo", Index: 2, ID: "Thing:1337"}},
	}

	for _, row := range table {
		t.Run(row.point, func(t *testing.T) {
			t.Parallel()
			pointData, err := executorGetPointData(row.point)
			if err != nil {
				t.Error(err.Error())
				return
			}

			assert.Equal(t, row.data, pointData)
		})
	}
}

func TestFindInsertionPoint_bailOnNil(t *testing.T) {
	t.Parallel()
	// we want the list of insertion points that point to
	planInsertionPoint := []string{"post", "author"}

	result := execresult.NewObjectFromMap(map[string]interface{}{
		"post": map[string]interface{}{
			"author": nil,
		},
	})

	// the selection we're going to make
	stepSelectionSet := ast.SelectionSet{
		&ast.Field{
			Name: "user",
			Definition: &ast.FieldDefinition{
				Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
			},
			SelectionSet: ast.SelectionSet{
				&ast.Field{
					Name: "firstName",
					Definition: &ast.FieldDefinition{
						Type: ast.NamedType("String", &ast.Position{}),
					},
				},
			},
		},
	}

	generatedPoint, missingIDPoints, err := executorFindInsertionPoints(&ExecutionContext{logger: &DefaultLogger{}}, planInsertionPoint, stepSelectionSet, result, [][]string{}, nil)
	if err != nil {
		t.Error(t, err)
		return
	}

	assert.Empty(t, generatedPoint)
	assert.Empty(t, missingIDPoints)
}

func TestFindInsertionPoint_stitchIntoObject(t *testing.T) {
	t.Parallel()
	// we want the list of insertion points that point to
	planInsertionPoint := []string{"users", "photoGallery", "author"}

	// pretend we are in the middle of stitching a larger object
	startingPoint := [][]string{{"users:0"}}

	// there are 3 total insertion points in this example
	finalInsertionPoint := [][]string{
		{"users:0", "photoGallery:0", "author#1"},
		{"users:0", "photoGallery:1", "author#2"},
		{"users:0", "photoGallery:2", "author#3"},
	}

	// the selection we're going to make
	stepSelectionSet := ast.SelectionSet{
		&ast.Field{
			Name: "photoGallery",
			Definition: &ast.FieldDefinition{
				Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
			},
			SelectionSet: ast.SelectionSet{
				&ast.Field{
					Name: "author",
					Definition: &ast.FieldDefinition{
						Type: ast.NamedType("User", &ast.Position{}),
					},
					SelectionSet: ast.SelectionSet{
						&ast.Field{
							Name: "totalLikes",
							Definition: &ast.FieldDefinition{
								Type: ast.NamedType("Int", &ast.Position{}),
							},
						},
						&ast.Field{
							Name: "id",
							Definition: &ast.FieldDefinition{
								Type: ast.NamedType("ID", &ast.Position{}),
							},
						},
					},
				},
			},
		},
	}

	// the result of the step
	result := execresult.NewObjectFromMap(map[string]interface{}{
		"photoGallery": []interface{}{
			map[string]interface{}{
				"author": map[string]interface{}{
					"id": "1",
				},
			},
			map[string]interface{}{
				"author": map[string]interface{}{
					"id": "2",
				},
			},
			map[string]interface{}{
				"author": map[string]interface{}{
					"id": "3",
				},
			},
		},
	})

	generatedPoint, missingIDPoints, err := executorFindInsertionPoints(&ExecutionContext{logger: &DefaultLogger{}}, planInsertionPoint, stepSelectionSet, result, startingPoint, nil)
	if err != nil {
		t.Error(t, err)
		return
	}

	assert.Equal(t, finalInsertionPoint, generatedPoint)
	assert.Empty(t, missingIDPoints)
}

func TestFindInsertionPoint_listEntryMissingID(t *testing.T) {
	t.Parallel()
	// the last point of the plan is the list itself, so each entry needs an id
	planInsertionPoint := []string{"users", "photoGallery"}

	// pretend we are in the middle of stitching a larger object
	startingPoint := [][]string{{"users:0"}}

	// photo 1 has no id, so only photo 0 and photo 2 become insertion points
	finalInsertionPoint := [][]string{
		{"users:0", "photoGallery:0#1"},
		{"users:0", "photoGallery:2#3"},
	}
	expectedMissingIDPoints := [][]string{
		{"users:0", "photoGallery:1"},
	}

	// the selection we're going to make
	stepSelectionSet := ast.SelectionSet{
		&ast.Field{
			Name: "photoGallery",
			Definition: &ast.FieldDefinition{
				Type: ast.ListType(ast.NamedType("Photo", &ast.Position{}), &ast.Position{}),
			},
			SelectionSet: ast.SelectionSet{
				&ast.Field{
					Name: "id",
					Definition: &ast.FieldDefinition{
						Type: ast.NamedType("ID", &ast.Position{}),
					},
				},
			},
		},
	}

	// the result of the step
	result := execresult.NewObjectFromMap(map[string]interface{}{
		"photoGallery": []interface{}{
			map[string]interface{}{"id": "1"},
			map[string]interface{}{},
			map[string]interface{}{"id": "3"},
		},
	})

	generatedPoint, missingIDPoints, err := executorFindInsertionPoints(&ExecutionContext{logger: &DefaultLogger{}}, planInsertionPoint, stepSelectionSet, result, startingPoint, nil)
	require.NoError(t, err)

	assert.Equal(t, finalInsertionPoint, generatedPoint)
	assert.Equal(t, expectedMissingIDPoints, missingIDPoints)
}

func TestSingleObjectWithColonInID(t *testing.T) {
	t.Parallel()
	source := make(map[string]interface{})
	_ = json.Unmarshal([]byte(
		`{"hello": {"id": "Thing:1337", "firstName": "Foo", "lastName": "bar"}}`),
		&source,
	)

	value, err := executorExtractValue(&ExecutionContext{logger: &DefaultLogger{}}, execresult.NewObjectFromMap(source), []string{"hello#Thing:1337"})
	if err != nil {
		t.Error(err.Error())
		return
	}

	assert.Equal(t, map[string]interface{}{
		"id": "Thing:1337", "firstName": "Foo", "lastName": "bar",
	}, value.ToMap())
}

// TestExecutor_plansWithManyDeepDependencies test that two `Then` works without races
// Test provides quite deep query to illustrate problem with
// reused memory during slice `appends`
func TestExecutor_plansWithManyDeepDependencies(t *testing.T) {
	t.Parallel()

	// the query we want to execute is
	//	{
	//		user {						<- serviceA
	//			parent {				<- serviceA
	//				parent {			<- serviceA
	//					id  			<- serviceA
	//					house {			<- serviceB
	//						address		<- serviceC
	//						cats {		<- serviceC
	//							id  	<- serviceC
	//							name	<- serviceD
	//						}
	//					}
	//				}
	//			}
	//		}
	//	}

	// test helpers
	definitionFactory := func(s string) *ast.FieldDefinition {
		return &ast.FieldDefinition{
			Type: ast.NamedType(s, &ast.Position{}),
		}
	}
	definitionListFactory := func(s string) *ast.FieldDefinition {
		return &ast.FieldDefinition{
			Type: ast.ListType(ast.NamedType(s, &ast.Position{}), &ast.Position{}),
		}
	}
	idFieldFactory := func() *ast.Field {
		return &ast.Field{
			Name:       "id",
			Definition: definitionFactory("ID"),
		}
	}

	// build a query plan that the executor will follow
	result, err := (&ParallelExecutor{}).Execute(&ExecutionContext{
		logger:         &DefaultLogger{},
		RequestContext: context.Background(),
		Plan: &QueryPlan{
			RootStep: &QueryPlanStep{
				Then: []*QueryPlanStep{
					{
						ParentType:     typeNameQuery,
						InsertionPoint: []string{},
						SelectionSet: ast.SelectionSet{
							&ast.Field{
								Name:       "user",
								Definition: definitionFactory("User"),
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name:       "parent",
										Definition: definitionFactory("User"),
										SelectionSet: ast.SelectionSet{
											&ast.Field{
												Name:       "parent",
												Definition: definitionFactory("User"),
												SelectionSet: ast.SelectionSet{
													idFieldFactory(),
												},
											},
										},
									},
								},
							},
						},
						Queryer: &graphql.MockSuccessQueryer{
							Value: map[string]interface{}{
								"user": map[string]interface{}{
									"parent": map[string]interface{}{
										"parent": map[string]interface{}{
											"id": "1",
										},
									},
								},
							},
						},
						Then: []*QueryPlanStep{
							{
								ParentType:     "House",
								InsertionPoint: []string{"user", "parent", "parent"},
								SelectionSet: ast.SelectionSet{
									&ast.Field{
										Name:       "house",
										Definition: definitionFactory("House"),
										SelectionSet: ast.SelectionSet{
											idFieldFactory(),
											&ast.Field{
												Name:       "cats",
												Definition: definitionListFactory("Cat"),
												SelectionSet: ast.SelectionSet{
													idFieldFactory(),
												},
											},
										},
									},
								},
								Queryer: &graphql.MockSuccessQueryer{
									Value: map[string]interface{}{"node": map[string]interface{}{
										"house": map[string]interface{}{
											"id": "2",
											"cats": []interface{}{
												map[string]interface{}{"id": "3"},
											},
										},
									}},
								},
								Then: []*QueryPlanStep{
									{
										ParentType:     "House",
										InsertionPoint: []string{"user", "parent", "parent", "house"},
										SelectionSet: ast.SelectionSet{
											idFieldFactory(),
											&ast.Field{
												Name:       "address",
												Definition: definitionFactory("String"),
											},
										},
										Queryer: &graphql.MockSuccessQueryer{Value: map[string]interface{}{
											"node": map[string]interface{}{
												"id":      "2",
												"address": "Cats street",
											},
										}},
									},
									{
										ParentType:     "User",
										InsertionPoint: []string{"user", "parent", "parent", "house", "cats"},
										SelectionSet: ast.SelectionSet{
											idFieldFactory(),
											&ast.Field{
												Name:       "name",
												Definition: definitionFactory("String"),
											},
										},
										Queryer: &graphql.MockSuccessQueryer{
											Value: map[string]interface{}{
												"node": map[string]interface{}{
													"id": "3", "name": "kitty",
												},
											},
										},
									},
								},
							},
						},
					},
				},
			},
		},
	})
	if err != nil {
		t.Errorf("Encountered error executing plan: %v", err.Error())
		return
	}

	// make sure we got the right values back
	assert.NotNil(t, result)
	assert.Equal(t, map[string]interface{}{
		"user": map[string]interface{}{
			"parent": map[string]interface{}{
				"parent": map[string]interface{}{
					"id": "1",
					"house": map[string]interface{}{
						"id":      "2",
						"address": "Cats street",
						"cats": []interface{}{
							map[string]interface{}{"id": "3", "name": "kitty"},
						},
					},
				},
			},
		},
	}, result)
}
