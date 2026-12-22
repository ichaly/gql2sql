package main

import (
	"context"
	"errors"
	"fmt"
	"regexp"
	"slices"
	"strings"
	"unicode/utf8"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/examples/cmsmeta"
)

var validationActions = []string{"create", "update"}
var validationRules = []string{"required", "minimum", "maximum"}

// Only the example's editable text and integer fields accept bounds.
var validationFields = slices.DeleteFunc(fieldChoices(), func(name string) bool {
	switch name {
	case "*", "author", "createdAt", "status", "criteria", "recyclable":
		return true
	}
	return strings.HasSuffix(name, "Id")
})

func validationCollection() cmsmeta.Collection {
	return cmsmeta.Collection{Zh: "写入校验", En: "Write validation", Display: "collection", Fields: map[string]cmsmeta.Label{
		"policy_id":  {Zh: "所属策略", En: "Policy"},
		"collection": {Zh: "校验集合", En: "Collection", Control: "collection", Options: restrictedCollections},
		"operation":  {Zh: "写入操作", En: "Operation", Options: validationActions},
		"field_name": {Zh: "校验字段", En: "Field", Control: "validationField", Options: validationFields},
		"rule":       {Zh: "校验规则", En: "Rule", Options: validationRules},
		"threshold":  {Zh: "数值或字符数", En: "Value or character count", Control: "threshold"},
	}}
}

func validationDDL(driver string) string {
	return `CREATE TABLE app_validations(id INTEGER PRIMARY KEY,tenant_id VARCHAR(20) NOT NULL,policy_id INTEGER NOT NULL,
 collection VARCHAR(32) NOT NULL CHECK(` + allowed(driver, "collection", restrictedCollections) + `),
 operation VARCHAR(16) NOT NULL CHECK(` + allowed(driver, "operation", validationActions) + `),
 field_name VARCHAR(64) NOT NULL CHECK(` + allowed(driver, "field_name", validationFields) + `),
 rule VARCHAR(16) NOT NULL CHECK(` + allowed(driver, "rule", validationRules) + `),
 threshold INT4,
 CHECK(` + fieldConstraint(driver) + `),
 CHECK((rule='required' AND threshold IS NULL) OR (rule<>'required' AND threshold IS NOT NULL)),
 UNIQUE(tenant_id,policy_id,collection,operation,field_name,rule),
 FOREIGN KEY(policy_id) REFERENCES app_policies(id) ON DELETE CASCADE,
 FOREIGN KEY(policy_id,tenant_id) REFERENCES app_policies(id,tenant_id) ON DELETE CASCADE);
`
}

type validation struct {
	field, rule string
	threshold   int
}

func (my validation) check(value any, supplied, creating bool) error {
	if !creating && !supplied {
		return nil
	}
	if my.rule == "required" {
		s, text := value.(string)
		if value == nil || text && strings.TrimSpace(s) == "" {
			return fmt.Errorf("validation required %s", my.field)
		}
		return nil
	}
	if value == nil {
		return nil
	}
	var n int
	switch v := value.(type) {
	case int:
		n = v
	case string:
		n = utf8.RuneCountInString(v)
	default:
		return unavailable
	}
	if my.rule == "minimum" && n < my.threshold || my.rule == "maximum" && n > my.threshold {
		return fmt.Errorf("validation %s %s %d", my.rule, my.field, my.threshold)
	}
	return nil
}

func validateSite(s *engine.Schema) error {
	if s.ReadOnly() {
		return nil
	}
	color := regexp.MustCompile(`^#[0-9a-fA-F]{6}$`)
	validateTheme := func(_ context.Context, in engine.WriteInput) error {
		for key := range themeKeys["theme_overrides"] {
			if value, ok := in.Value("theme_overrides." + key); ok && value != nil {
				text, _ := value.(string)
				if !color.MatchString(text) {
					return errors.New("invalid theme color")
				}
			}
		}
		return nil
	}
	if err := s.OnWrite("app_accounts", "主题颜色使用 #RRGGBB。", engine.WriteHooks{ValidateInput: validateTheme}); err != nil {
		return err
	}
	return s.OnWrite("app_site_settings", "标志和主题颜色使用 #RRGGBB。登录页外观可选 auto、light 或 dark。", engine.WriteHooks{ValidateInput: func(ctx context.Context, in engine.WriteInput) error {
		if value, ok := in.Value("default_appearance"); ok {
			text, _ := value.(string)
			if !slices.Contains(appearances, text) {
				return errors.New("invalid login appearance")
			}
		}
		if value, ok := in.Value("project_color"); ok && value != nil {
			text, _ := value.(string)
			if !color.MatchString(text) {
				return errors.New("invalid project color")
			}
		}
		return validateTheme(ctx, in)
	}})
}

func validateContent(s *engine.Schema) error {
	if s.ReadOnly() {
		return nil
	}
	for _, collection := range restrictedCollections {
		name := "app_" + collection
		table := s.Table(name)
		if table == nil || table.ReadOnly() {
			continue
		}
		columns := map[string]string{}
		for _, f := range table.Fields() {
			columns[f.Name] = f.Column
		}
		if fields := defaultTargets[collection]; len(fields) != 0 {
			for _, field := range fields {
				if columns[field] != defaultColumn(field) {
					return fmt.Errorf("invalid default target %s.%s", collection, field)
				}
			}
			if err := s.OnWrite(name, "缺省字段使用当前账号的策略默认值。", engine.WriteHooks{InsertDefaults: func(ctx context.Context) map[string]any {
				who, _ := ctx.Value(identity{}).(session)
				return who.defaults[collection]
			}}); err != nil {
				return err
			}
		}
		if err := s.OnWrite(name, "按当前账号的有效策略校验写入字段。", engine.WriteHooks{ValidateInput: func(ctx context.Context, in engine.WriteInput) error {
			who, _ := ctx.Value(identity{}).(session)
			if collection == "panels" {
				if err := checkPanelRange(in); err != nil {
					return err
				}
			}
			if len(who.validations) == 0 {
				return nil
			}
			action := "update"
			if in.Creating {
				action = "create"
			}
			for _, rule := range who.validations[permission{collection, action}] {
				col := columns[rule.field]
				if col == "" {
					return unavailable
				}
				v, ok := in.Value(col)
				if err := rule.check(v, ok, in.Creating); err != nil {
					return err
				}
			}
			return nil
		}}); err != nil {
			return err
		}
	}
	return nil
}
