package gql2sql

import (
	"context"
	"encoding/json"
)

// IntrospectionQuery is the standard graphql-js getIntrospectionQuery document.
// Register it in Config.Documents when the host allows schema export.
const IntrospectionQuery = `
query IntrospectionQuery {
  __schema {
    queryType { name kind }
    mutationType { name kind }
    subscriptionType { name kind }
    types {
      ...FullType
    }
    directives {
      name
      description
      locations
      args {
        ...InputValue
      }
    }
  }
}
fragment FullType on __Type {
  kind
  name
  description
  fields(includeDeprecated: true) {
    name
    description
    args {
      ...InputValue
    }
    type {
      ...TypeRef
    }
    isDeprecated
    deprecationReason
  }
  inputFields {
    ...InputValue
  }
  interfaces {
    ...TypeRef
  }
  enumValues(includeDeprecated: true) {
    name
    description
    isDeprecated
    deprecationReason
  }
  possibleTypes {
    ...TypeRef
  }
}
fragment InputValue on __InputValue {
  name
  description
  type { ...TypeRef }
  defaultValue
}
fragment TypeRef on __Type { kind name ofType { name kind ofType { name kind ofType { name kind ofType { name kind ofType { name kind ofType { name kind ofType { name kind ofType { name kind ofType { name kind } } } } } } } } } }
`

// Introspect returns the JSON data object expected by buildClientSchema.
// The host chooses where to publish it. Normal document and authentication rules apply.
func (my *Engine) Introspect(ctx context.Context) (json.RawMessage, error) {
	result := my.Execute(ctx, IntrospectionQuery, "", nil)
	if len(result.Errors) != 0 {
		return nil, result.Errors[0]
	}
	return json.Marshal(result.Data)
}
