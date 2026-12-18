package main

import (
	"maps"
	"slices"
	"strings"

	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

// Keep workflow state and required inputs outside this editor.
var defaultTargets = map[string][]string{"products": {"stock", "categoryId"}, "articles": {"body", "categoryId"}, "translations": {"body"}, "authors": {"bio"}}

func defaultColumn(field string) string {
	if field == "categoryId" {
		return "category_id"
	}
	return field
}

func defaultCollection() cmsmeta.Collection {
	var fields []string
	for _, names := range defaultTargets {
		fields = append(fields, names...)
	}
	slices.Sort(fields)
	return cmsmeta.Collection{Zh: "新增默认值", En: "Create defaults", Display: "collection", Fields: map[string]cmsmeta.Label{
		"policy_id":     {Zh: "所属策略", En: "Policy"},
		"collection":    {Zh: "默认值集合", En: "Collection", Control: "collection", Options: slices.Sorted(maps.Keys(defaultTargets))},
		"field_name":    {Zh: "默认值字段", En: "Field", Control: "defaultField", Options: slices.Compact(fields)},
		"text_value":    {Zh: "默认文本", En: "Default text", Control: "defaultText"},
		"category_id":   {Zh: "默认分类", En: "Default category", Control: "defaultCategory"},
		"integer_value": {Zh: "默认整数", En: "Default integer", Control: "defaultInteger"},
	}}
}

func defaultDDL(driver string) string {
	var pairs []string
	for _, collection := range slices.Sorted(maps.Keys(defaultTargets)) {
		pairs = append(pairs, "("+allowed(driver, "collection", []string{collection})+" AND "+allowed(driver, "field_name", defaultTargets[collection])+")")
	}
	return `CREATE TABLE app_field_defaults(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,policy_id INTEGER NOT NULL,
 collection VARCHAR(32) NOT NULL,field_name VARCHAR(64) NOT NULL,text_value TEXT,integer_value INT4,category_id INTEGER,
 CHECK(` + strings.Join(pairs, " OR ") + `),
 CHECK((field_name='stock' AND category_id IS NULL AND integer_value IS NOT NULL AND integer_value BETWEEN 0 AND 32767 AND text_value IS NULL)
    OR (field_name='categoryId' AND category_id IS NOT NULL AND integer_value IS NULL AND text_value IS NULL)
    OR (field_name IN ('body','bio') AND category_id IS NULL AND integer_value IS NULL AND text_value IS NOT NULL)),
 UNIQUE(tenant_id,policy_id,collection,field_name),
 FOREIGN KEY(category_id) REFERENCES app_categories(id),
 FOREIGN KEY(category_id,tenant_id) REFERENCES app_categories(id,tenant_id),
 FOREIGN KEY(policy_id) REFERENCES app_policies(id) ON DELETE CASCADE,
 FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
`
}

func (my *session) addDefault(collection, field, text string, number int, category *int64) {
	if my.defaults == nil {
		my.defaults = make(map[string]map[string]any)
	}
	row := my.defaults[collection]
	if row == nil {
		row = map[string]any{}
		my.defaults[collection] = row
	}
	var value any = text
	field = defaultColumn(field)
	if category != nil {
		value = *category
	} else if field == "stock" {
		value = number
	}
	// Never let SQL row ordering pick between conflicting policies.
	if previous, ok := row[field]; ok && previous != value {
		value = nil
	}
	row[field] = value
}
