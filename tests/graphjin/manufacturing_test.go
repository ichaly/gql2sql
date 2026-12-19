package graphjintest

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"

	engine "gitee.com/ichaly/gql2sql"
	"gitee.com/ichaly/gql2sql/extensions/gateway"
	"gitee.com/ichaly/gql2sql/extensions/openapi"
	"github.com/ettle/strcase"
)

func checkManufacturing(t *testing.T, db *sql.DB, d database, cases inventory) {
	t.Run("assembly", func(t *testing.T) { checkAssembly(t, db, d, cases) })
	t.Run("schedule", func(t *testing.T) { checkSchedule(t, db, d, cases) })
	t.Run("roasting", func(t *testing.T) { checkRoasting(t, db, d, cases) })
	t.Run("measurements", func(t *testing.T) { checkMeasurements(t, db, d, cases) })
	t.Run("paper", func(t *testing.T) { checkPaper(t, db, d, cases) })
}

func checkAssembly(t *testing.T, db *sql.DB, d database, cases inventory) {
	type row = map[string]any
	cfg := exampleConfig("mfg_")
	const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
	addAgentTables(t, db, &cfg,
		agentFixture{"customers", head + "name VARCHAR(16),priority_tier INTEGER", "(1,'A','River',2),(2,'B','Hidden',9)", "id name priority_tier"},
		agentFixture{"pcb_designs", head + "design_code VARCHAR(8),product_name VARCHAR(12),layer_count INTEGER,material VARCHAR(8),target_impedance_ohms INTEGER", "(1,'A','D1','Radio',6,'FR4',50),(2,'B','D2','Private',4,'FR4',36)", "id design_code product_name layer_count material target_impedance_ohms"},
		agentFixture{"design_revisions", head + "revision VARCHAR(4),status VARCHAR(8),gerber_path VARCHAR(20),stackup_note VARCHAR(16)", "(1,'A','R1','new','board.zip',NULL),(2,'B','R2','old','hidden.zip','secret')", "id revision status gerber_path stackup_note"},
		agentFixture{"fab_orders", head + "order_code VARCHAR(20),status VARCHAR(8),priority INTEGER,due_date INTEGER,panel_qty INTEGER,customer_id INTEGER,design_id INTEGER,revision_id INTEGER",
			"(1,'A','FO-260701-ALPHA','active',2,31,10,1,1,1),(2,'A','FO-B','new',1,32,15,2,2,2),(3,'B','FO-C','private',0,33,19,1,1,1)", "id order_code status priority due_date panel_qty customer_id design_id revision_id"},
		agentFixture{"bom_items", head + "design_id INTEGER,sku VARCHAR(8),description VARCHAR(16),criticality INTEGER",
			"(1,'A',1,'P1','first',4),(2,'A',1,'P1','second',3),(3,'B',1,'P2','hidden',1),(4,'A',2,'P3','other',2)", "id design_id sku description criticality"},
		agentFixture{"ncr_reports", head + "order_id INTEGER,defect_code VARCHAR(8),severity INTEGER,status VARCHAR(8)", "(1,'A',1,'S1',4,'open'),(2,'A',2,'S2',2,'closed'),(3,'B',1,'S3',1,'hidden')", "id order_id defect_code severity status"},
		agentFixture{"panels", head + "order_id INTEGER,panel_code VARCHAR(8),current_step VARCHAR(8),status VARCHAR(8),scrap_flag INTEGER", "(1,'A',1,'F1','drill','new',0),(2,'B',1,'F2','inspect','private',1)", "id order_id panel_code current_step status scrap_flag"},
		agentFixture{"shipments", head + "order_id INTEGER,ship_date INTEGER,carrier VARCHAR(8),status VARCHAR(8)", "(1,'A',1,12,'SF','sent'),(2,'A',2,10,'UPS','new'),(3,'B',1,11,'SF','private')", "id order_id ship_date carrier status"},
	)
	for i := range cfg.Resources {
		r := &cfg.Resources[i]
		if r.Table == "mfg_fab_orders" {
			r.Joins = map[string]engine.Join{"customers": {Column: "customer_id", Table: "mfg_customers"}, "pcbDesigns": {Column: "design_id", Table: "mfg_pcb_designs"}, "designRevisions": {Column: "revision_id", Table: "mfg_design_revisions"}}
		}
	}
	var requests atomic.Int32
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.URL.Path != "/parts/P1" {
			t.Errorf("unexpected part request %s %s", r.Method, r.URL.Path)
			http.NotFound(w, r)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprint(w, `{"data":{"sku":"P1","name":"Sensor","lifecycle":"active","inventory_qty":40,"lead_time_days":3,"preferred_supplier":"unselected"}}`)
	}))
	defer srv.Close()
	spec, err := os.ReadFile(filepath.Join(os.Getenv("GRAPHJIN_UPSTREAM"), "examples/pcb-fab/specs/parts.yaml"))
	if err != nil {
		t.Fatal(err)
	}
	source := openapi.Source{Document: spec, BaseURL: srv.URL, Transport: srv.Client().Transport, Queries: map[string]openapi.Query{"getPartBySku": {Name: "supplierPart", Envelope: "data", Join: &openapi.Join{Table: "mfg_bom_items", Column: "sku", Param: "sku"}}}, Authorize: func(context.Context, string, map[string]any) (openapi.Authorization, error) {
		return openapi.Authorization{}, nil
	}}
	cfg.Extensions = []engine.Extension{source.Register}
	check := exampleCheck(t, db, d, cfg, cases)
	const links = `mfg_fab_orders r
 LEFT JOIN mfg_pcb_designs pcb_designs ON pcb_designs.id=r.design_id AND pcb_designs.tenant='A'
 LEFT JOIN mfg_design_revisions design_revisions ON design_revisions.id=r.revision_id AND design_revisions.tenant='A' `
	const order = "id order_code status priority due_date "
	const design = "pcb_designs.design_code pcb_designs.layer_count pcb_designs.material pcb_designs.target_impedance_ohms design_revisions.revision design_revisions.gerber_path design_revisions.stackup_note"
	bom := exampleRows(t, db, "id sku description criticality", "mfg_bom_items r WHERE tenant='A' AND design_id=1 ORDER BY id LIMIT 10", 2)
	for _, item := range bom {
		item["supplier_part"] = row{"sku": "P1", "name": "Sensor", "lifecycle": "active", "inventory_qty": 40, "lead_time_days": 3}
	}
	check("pcb-fab", "dfm_review_context", row{
		"fab_orders":  exampleRows(t, db, order+design, links+"WHERE r.tenant='A' AND r.order_code='FO-260701-ALPHA' LIMIT 1", 1),
		"bom_items":   bom,
		"ncr_reports": exampleRows(t, db, "id defect_code severity status", "mfg_ncr_reports r WHERE tenant='A' AND order_id=1 LIMIT 5", 1),
	}, "pcb_designs", "design_revisions")
	check("pcb-fab", "fab_order_context", row{
		"fab_orders": exampleRows(t, db, order+"panel_qty customers.name customers.priority_tier pcb_designs.product_name design_revisions.status "+design, links+"LEFT JOIN mfg_customers customers ON customers.id=r.customer_id AND customers.tenant='A' WHERE r.tenant='A' ORDER BY r.priority LIMIT 10", 2),
		"panels":     exampleRows(t, db, "id order_id panel_code current_step status scrap_flag", "mfg_panels r WHERE tenant='A' ORDER BY id LIMIT 10", 1),
		"shipments":  exampleRows(t, db, "id order_id ship_date carrier status", "mfg_shipments r WHERE tenant='A' ORDER BY ship_date LIMIT 10", 2),
	}, "customers", "pcb_designs", "design_revisions")
	if requests.Load() != 1 {
		t.Fatal("supplier requests", requests.Load())
	}
}

// Each measurement has a different value. Include reversed order, limit
// overflow and an out-of-scope row that would otherwise rank first.
type reportTable struct {
	name, fields, order string
	limit               int
}

func reportTables(t *testing.T, db *sql.DB, d database, cfg *engine.Config, tables ...reportTable) map[string]any {
	t.Helper()
	want := map[string]any{}
	for _, spec := range tables {
		fields := strings.Fields(spec.fields)
		order, _, _ := strings.Cut(spec.order, " ")
		if !slices.Contains(fields, order) {
			fields = append(fields, order)
		}
		cols := []string{"tenant VARCHAR(2)", "id INTEGER PRIMARY KEY"}
		for _, field := range fields[1:] {
			cols = append(cols, d.dialect.Quote(field)+" INTEGER")
		}
		var values []string
		for i := 1; i <= spec.limit+2; i++ {
			tenant := "'A'"
			if i == spec.limit+2 {
				tenant = "'B'"
			}
			row := []string{tenant, strconv.Itoa(i)}
			for j, field := range fields[1:] {
				value := i*100 + j
				if field == order && !strings.Contains(spec.order, "DESC") {
					value = 2000 - value
				}
				row = append(row, strconv.Itoa(value))
			}
			values = append(values, "("+strings.Join(row, ",")+")")
		}
		addAgentTables(t, db, cfg, agentFixture{spec.name, strings.Join(cols, ","), strings.Join(values, ","), strings.Join(fields, " ")})
		want[spec.name] = exampleRows(t, db, spec.fields, "mfg_"+spec.name+" r WHERE tenant='A' ORDER BY "+spec.order+" LIMIT "+strconv.Itoa(spec.limit), spec.limit)
	}
	return want
}

func checkPaper(t *testing.T, db *sql.DB, d database, cases inventory) {
	// Use a separate pool and dialect for the warehouse on every run.
	other := replayDatabases[(slices.IndexFunc(replayDatabases, func(v database) bool { return v.name == d.name })+1)%len(replayDatabases)]
	if other.testDSN() == "" {
		t.Skip("requires disposable warehouse database")
	}
	warehouse, err := sql.Open(other.driver, other.testDSN())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { warehouse.Close() })
	warehouse.SetMaxOpenConns(1)
	erp, stock := exampleConfig("mfg_"), exampleConfig("mfg_")
	downtime := reportTables(t, db, d, &erp,
		reportTable{"downtime_events", "id machine_id occurred_at minutes_down reason severity status", "occurred_at DESC", 10},
		reportTable{"quality_holds", "id work_order_id created_at defect_type severity status", "created_at DESC", 10})
	maps.Copy(downtime, reportTables(t, warehouse, other, &stock,
		reportTable{"oee_daily", "id machine_code production_date availability_pct performance_pct quality_pct oee_pct", "production_date DESC", 10},
		reportTable{"scrap_rates", "id machine_code production_date board_grade_code scrap_pct cause", "production_date DESC", 10}))
	rolls := reportTables(t, db, d, &erp, reportTable{"paper_rolls", "id roll_code paper_type gsm remaining_kg reorder_point_kg supplier status", "remaining_kg", 10})
	maps.Copy(rolls, reportTables(t, warehouse, other, &stock,
		reportTable{"material_price_index", "id paper_type week_start price_per_kg trend", "week_start DESC", 10},
		reportTable{"demand_history", "id customer_id board_grade_code week_start ordered_m_2 rush_m_2", "week_start DESC", 10}))
	erpRoots := map[string]bool{}
	for _, r := range erp.Resources {
		erpRoots[strings.TrimPrefix(r.Table, "mfg_")] = true
	}
	ctx := t.Context()
	h, err := gateway.Compose(ctx, gateway.Config{Services: []gateway.Service{
		{Name: "erp", Local: exampleEngine(t, db, d, erp)},
		{Name: "warehouse", Local: exampleEngine(t, warehouse, other, stock)},
	}})
	if err != nil {
		t.Fatal(err)
	}
	w := gatewayResponse(ctx, h, schemaQuery)
	var response struct {
		Data   json.RawMessage
		Errors []json.RawMessage
	}
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil || w.Code != 200 || len(response.Errors) != 0 {
		t.Fatal(err, w.Code, string(w.Body.Bytes()))
	}
	schema, err := parseClientSchema(response.Data)
	if err != nil {
		t.Fatal(err)
	}
	for name, want := range map[string]map[string]any{"downtime_quality_context": downtime, "roll_stock_context": rolls} {
		t.Run(name, func(t *testing.T) {
			doc := cases.documentAt(t, "examples/corrugated-plant/queries/"+name+".graphql", 1, 1)
			q, err := schema.explicit(doc, nil)
			if err != nil {
				t.Fatal(err)
			}
			check := func(ctx context.Context, result map[string]any) {
				t.Helper()
				expected, err := json.Marshal(result)
				if err != nil {
					t.Fatal(err)
				}
				gatewayCheck(t, ctx, h)(q, string(expected))
			}
			check(t.Context(), map[string]any{"data": want})
			// The denied source fails as a unit. The other service still
			// returns its entire ordered projection, not a subset of rows.
			for key := range want {
				partial := maps.Clone(want)
				for field := range partial {
					if erpRoots[key] == erpRoots[field] {
						delete(partial, field)
					}
				}
				check(context.WithValue(t.Context(), exampleDenied{}, strcase.ToCamel(key)), map[string]any{
					"data":   partial,
					"errors": []map[string]any{{"message": "access denied", "extensions": nil, "path": []string{key}}},
				})
			}
		})
	}
}

func checkMeasurements(t *testing.T, db *sql.DB, d database, cases inventory) {
	for _, tc := range []struct {
		example, name string
		tables        []reportTable
	}{
		{"pcb-fab", "yield_context", []reportTable{
			{"yield_by_layer_count", "id week_start layer_count started_panels passed_panels yield_pct", "week_start DESC", 6},
			{"defect_pareto", "id week_start defect_code station defect_count escaped_count", "defect_count DESC", 5},
			{"process_capability", "id process_step metric cpk sample_count status", "cpk", 5},
			{"wip_aging", "id order_code current_step age_hours blocker", "age_hours DESC", 5},
		}},
		{"coffee-roastery", "batch_quality_snapshot", []reportTable{
			{"roast_batches", "id batch_code profile_id green_lot_id machine_id started_at final_temp_c target_temp_c development_seconds yield_kg", "started_at DESC", 5},
			{"qc_cupping_scores", "id batch_id total_score defects notes", "scored_at DESC", 5},
			{"roast_sensor_samples", "id batch_id recorded_at bean_temp_c ror_c_per_min gas_percent airflow_percent", "recorded_at DESC", 12},
		}},
	} {
		cfg := exampleConfig("mfg_")
		want := reportTables(t, db, d, &cfg, tc.tables...)
		exampleCheck(t, db, d, cfg, cases)(tc.example, tc.name, want)
	}
}

func checkSchedule(t *testing.T, db *sql.DB, d database, cases inventory) {
	cfg := exampleConfig("mfg_")
	const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
	addAgentTables(t, db, &cfg,
		agentFixture{"work_orders", head + "order_code VARCHAR(8),customer_id INTEGER,board_grade_id INTEGER,due_date INTEGER,quantity_m2 INTEGER,status VARCHAR(12),priority INTEGER",
			"(1,'A','WO1',1,2,19,400,'open',3),(2,'A','WO2',2,1,18,90,'new',2),(3,'B','WO3',1,1,17,80,'test',1)", "id order_code customer_id board_grade_id due_date quantity_m2 status priority"},
		agentFixture{"customers", head + "name VARCHAR(12),priority_tier INTEGER", "(1,'A','Paper',2),(2,'B','Hidden',1)", "id name priority_tier"},
		agentFixture{"board_grades", head + "grade_code VARCHAR(8),flute VARCHAR(4)", "(1,'A','K1','B'),(2,'B','K2','A')", "id grade_code flute"},
	)
	cfg.Resources[0].Joins = map[string]engine.Join{"customers": {Table: "mfg_customers", Column: "customer_id"}, "boardGrades": {Table: "mfg_board_grades", Column: "board_grade_id"}}
	want := reportTables(t, db, d, &cfg,
		reportTable{"corrugator_runs", "id work_order_id machine_id scheduled_start planned_minutes status operator", "scheduled_start", 10},
		reportTable{"converting_jobs", "id work_order_id job_code station status planned_minutes", "id", 10},
		reportTable{"shipments", "id work_order_id ship_date carrier status", "ship_date", 10})
	want["work_orders"] = exampleRows(t, db, "id order_code customer_id board_grade_id due_date quantity_m2 status priority customers.name customers.priority_tier board_grades.grade_code board_grades.flute",
		`mfg_work_orders r LEFT JOIN mfg_customers customers ON customers.id=r.customer_id AND customers.tenant='A'
 LEFT JOIN mfg_board_grades board_grades ON board_grades.id=r.board_grade_id AND board_grades.tenant='A'
 WHERE r.tenant='A' ORDER BY r.priority LIMIT 10`, 2)
	exampleCheck(t, db, d, cfg, cases)("corrugated-plant", "plant_schedule_context", want, "customers", "board_grades")
}

func checkRoasting(t *testing.T, db *sql.DB, d database, cases inventory) {
	cfg := exampleConfig("mfg_")
	const head = "id INTEGER PRIMARY KEY,tenant VARCHAR(2),"
	addAgentTables(t, db, &cfg,
		agentFixture{"production_orders", head + "customer_id INTEGER,product_name VARCHAR(12),quantity_bags INTEGER,bag_size_g INTEGER,requested_ship_date INTEGER,status VARCHAR(8),priority INTEGER",
			"(1,'A',1,'Light',4,250,18,'open',3),(2,'A',2,'Dark',5,500,20,'new',1),(3,'B',3,'Hidden',1,500,16,'other',2)", "id customer_id product_name quantity_bags bag_size_g requested_ship_date status priority"},
		agentFixture{"subscriptions", head + "customer_id INTEGER,product_name VARCHAR(12),next_ship_date INTEGER,bags_per_shipment INTEGER,active BOOLEAN",
			"(1,'A',2,'Dark',31,4,true),(2,'A',1,'Light',23,3,false),(3,'B',3,'Hidden',15,6,true)", "id customer_id product_name next_ship_date bags_per_shipment active"},
		agentFixture{"customer_tickets", head + "customer_id INTEGER,production_order_id INTEGER,subject VARCHAR(12),body VARCHAR(16),severity INTEGER,created_at INTEGER,status VARCHAR(8)",
			"(1,'A',1,1,'Package','Broken',3,16,'open'),(2,'A',2,2,'Refund','Returned',1,21,'closed'),(3,'B',3,3,'Other','Hidden',1,22,'open')", "id customer_id production_order_id subject body severity created_at status"},
	)
	daily := reportTables(t, db, d, &cfg,
		reportTable{"roast_schedule", "id profile_id scheduled_for machine_id target_output_kg status operator", "scheduled_for", 10},
		reportTable{"green_lots", "id lot_code origin remaining_kg cupping_score", "remaining_kg", 10})
	daily["subscriptions"] = exampleRows(t, db, "id customer_id product_name next_ship_date bags_per_shipment", "mfg_subscriptions r WHERE tenant='A' AND active=true ORDER BY next_ship_date LIMIT 10", 1)
	daily["production_orders"] = exampleRows(t, db, "id customer_id product_name quantity_bags bag_size_g requested_ship_date status priority", "mfg_production_orders r WHERE tenant='A' ORDER BY priority LIMIT 10", 2)
	issues := reportTables(t, db, d, &cfg, reportTable{"customers", "id name email segment account_tier preferred_origin", "id", 10})
	issues["customer_tickets"] = exampleRows(t, db, "id customer_id production_order_id subject body severity created_at", "mfg_customer_tickets r WHERE tenant='A' AND status='open' ORDER BY created_at DESC LIMIT 10", 1)
	issues["production_orders"] = exampleRows(t, db, "id customer_id product_name requested_ship_date status priority", "mfg_production_orders r WHERE tenant='A' ORDER BY requested_ship_date LIMIT 10", 2)
	check := exampleCheck(t, db, d, cfg, cases)
	check("coffee-roastery", "daily_roast_context", daily)
	check("coffee-roastery", "customer_issue_context", issues)
}
