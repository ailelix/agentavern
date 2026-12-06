package state

import (
	"encoding/json"
	"slices"
	"testing"
)

func TestFromMVUTutorialExample(t *testing.T) {
	input := `{
		"日期": ["03月15日", "今天的日期"],
		"时间": ["08:00", "当前时间"],
		"user": {
			"生命值": [100, "当前生命"]
		},
		"理": {
			"情绪状态": {
				"pleasure": [0.5, "愉悦度"]
			}
		}
	}`
	val, err := ParseJSON5([]byte(input))
	if err != nil {
		t.Fatalf("ParseJSON5: %v", err)
	}
	clean, schema, err := FromMVU(val)
	if err != nil {
		t.Fatalf("FromMVU: %v", err)
	}

	wantOrder := []string{"日期", "时间", "user", "理"}
	if !slices.Equal(schema.Root.Order, wantOrder) {
		t.Fatalf("order mismatch: got %v want %v", schema.Root.Order, wantOrder)
	}

	dateNode := schema.Root.Properties["日期"]
	if !dateNode.Described || dateNode.Type != "string" || dateNode.Description != "今天的日期" {
		t.Fatalf("unexpected 日期 node: %+v", dateNode)
	}
	pleasureNode := schema.Root.Properties["理"].Properties["情绪状态"].Properties["pleasure"]
	if !pleasureNode.Described || pleasureNode.Type != "number" || pleasureNode.Description != "愉悦度" {
		t.Fatalf("unexpected pleasure node: %+v", pleasureNode)
	}

	// Tuple and key order preserved in clean output.
	outBytes, err := json.Marshal(clean)
	if err != nil {
		t.Fatalf("Marshal clean: %v", err)
	}
	var roundTrip OrderedValue
	if err := json.Unmarshal(outBytes, &roundTrip); err != nil {
		t.Fatalf("Unmarshal roundTrip: %v", err)
	}
	dateVal, ok := roundTrip.Get("日期")
	if !ok || dateVal.Kind != KindArray || len(dateVal.Array) != 2 || dateVal.Array[0].Str != "03月15日" {
		t.Fatalf("tuple not preserved in clean: %s", outBytes)
	}
	var keys []string
	for _, f := range roundTrip.Fields {
		keys = append(keys, f.Key)
	}
	if !slices.Equal(keys, wantOrder) {
		t.Fatalf("clean key order mismatch: got %v want %v", keys, wantOrder)
	}
}

func TestFromMVUFujianExample(t *testing.T) {
	input := `{
		// top-level meta
		$meta: {
			extensible: false,
			required: ['舰船武备', '舰载机'],
			template: { slot: '' },
		},
		舰船武备: [['380mm主炮', '$__META_EXTENSIBLE__$'], '舰船的武器装备'],
		舰载机: [{
			可部署: {
				$meta: { extensible: true },
				'歼-15': [12, '数量'],
			},
		}, '舰载机编队'],
	}`
	val, err := ParseMVUData(input)
	if err != nil {
		t.Fatalf("ParseMVUData: %v", err)
	}
	clean, schema, err := FromMVU(val)
	if err != nil {
		t.Fatalf("FromMVU: %v", err)
	}

	if schema.Root.Extensible {
		t.Fatalf("expected root Extensible=false")
	}
	if _, hasMeta := clean.Get("$meta"); hasMeta {
		t.Fatalf("expected $meta removed from clean")
	}

	weapons := schema.Root.Properties["舰船武备"]
	if !weapons.Described || weapons.Type != "array" || !weapons.Extensible || weapons.Items == nil || weapons.Items.Type != "string" {
		t.Fatalf("unexpected 舰船武备 node: %+v", weapons)
	}
	cleanWeapons, _ := clean.Get("舰船武备")
	if len(cleanWeapons.Array[0].Array) != 1 || cleanWeapons.Array[0].Array[0].Str != "380mm主炮" {
		t.Fatalf("expected $__META_EXTENSIBLE__$ stripped from clean array, got %+v", cleanWeapons.Array[0])
	}

	aircraft := schema.Root.Properties["舰载机"]
	if !aircraft.Described || aircraft.Type != "object" {
		t.Fatalf("unexpected 舰载机 node: %+v", aircraft)
	}
	deployable := aircraft.Properties["可部署"]
	if !deployable.Extensible {
		t.Fatalf("expected 可部署 Extensible=true")
	}
	cleanAircraft, _ := clean.Get("舰载机")
	cleanDeployable, _ := cleanAircraft.Array[0].Get("可部署")
	if _, hasMeta := cleanDeployable.Get("$meta"); hasMeta {
		t.Fatalf("expected nested $meta removed from 可部署")
	}
}

func TestFromMVURecursiveExtensibleAndCutoff(t *testing.T) {
	input := `{
		"$meta": { "recursiveExtensible": true },
		"openBranch": {
			"nested": { "k": "v" },
			"strPair": ["a", "b"]
		},
		"closedBranch": {
			"$meta": { "extensible": false },
			"inner": { "x": 1 },
			"tupleStr": ["val", "desc"]
		},
		"explicitExt": {
			"$meta": { "extensible": true },
			"twoStrings": ["x", "y"]
		}
	}`
	val, err := ParseJSON5([]byte(input))
	if err != nil {
		t.Fatalf("ParseJSON5: %v", err)
	}
	_, schema, err := FromMVU(val)
	if err != nil {
		t.Fatalf("FromMVU: %v", err)
	}

	openBranch := schema.Root.Properties["openBranch"]
	if !openBranch.Extensible || !openBranch.Properties["nested"].Extensible {
		t.Fatalf("expected recursiveExtensible to propagate into openBranch.nested")
	}
	// openBranch does not have explicit $meta.extensible=true, so two-string array is still a tuple.
	if !openBranch.Properties["strPair"].Described {
		t.Fatalf("expected strPair under non-explicitly-extensible object to be a tuple")
	}

	closedBranch := schema.Root.Properties["closedBranch"]
	if closedBranch.Extensible {
		t.Fatalf("expected closedBranch Extensible=false")
	}
	if closedBranch.Properties["inner"].Extensible {
		t.Fatalf("expected explicit extensible:false to stop recursiveExtensible propagation")
	}
	if !closedBranch.Properties["tupleStr"].Described {
		t.Fatalf("expected tupleStr to be recognized as tuple")
	}

	explicitExt := schema.Root.Properties["explicitExt"]
	if explicitExt.Properties["twoStrings"].Described {
		t.Fatalf("expected twoStrings under explicitly extensible object NOT to be treated as tuple")
	}
}
