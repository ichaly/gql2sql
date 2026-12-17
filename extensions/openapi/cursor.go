package openapi

import "errors"

// Wrap only returned rows. A cached response can serve several orderings at once.
type cursorRow struct {
	data map[string]any
	page *page
}

func (my *cursorRow) token() (string, error) {
	values := make([]any, len(my.page.order))
	for i, by := range my.page.order {
		values[i] = my.data[by.col.key]
	}
	return my.page.cursor.Encode(values)
}

func (my *operation) validateKeys(result any) error {
	rows, ok := result.([]any)
	if !ok {
		return errors.New("expected an object list")
	}
	col := my.columns[my.query.CursorKey]
	seen := make(map[any]bool, len(rows))
	for _, row := range rows {
		key := col.value(row)
		if key == nil || seen[key] {
			return errors.New("missing or duplicate cursor key")
		}
		seen[key] = true
	}
	return nil
}

func (my *page) bind(op *operation, request []byte, args map[string]any) error {
	keys := make([]string, len(my.order))
	for i, by := range my.order {
		keys[i] = by.col.key + ":" + by.col.typ.Name()
	}
	c, err := op.cursors([]any{request, op.query.Envelope, op.query.CursorKey, args["where"], args["orderBy"], keys})
	if err != nil {
		return err
	}
	my.cursor = c
	token := args["after"]
	if my.backward {
		token = args["before"]
	}
	if token == nil {
		return nil
	}
	values, err := c.Decode(token.(string), len(keys))
	if err != nil {
		return err
	}
	my.boundary = make(map[string]any, len(keys))
	for i, by := range my.order {
		my.boundary[by.col.key] = values[i]
	}
	return nil
}
