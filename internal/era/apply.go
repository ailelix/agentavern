package era

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"

	"github.com/ailelix/AgenTavern/internal/state"
)

type executor struct {
	data    *state.OrderedValue
	schema  state.Schema
	ops     []state.PatchOp
	issues  []Issue
	noInAll map[*state.Node]bool
}

// Apply translates ERA commands into state.PatchOp values and executes each one
// sequentially via state.Apply, returning the resulting state, schema, executed ops, and issues.
func Apply(data *state.OrderedValue, schema state.Schema, cmds []Command) (*state.OrderedValue, state.Schema, []state.PatchOp, []Issue) {
	ex := &executor{
		noInAll: make(map[*state.Node]bool),
	}
	if data == nil {
		ex.data = state.NewObject()
	} else {
		ex.data = data.Clone()
	}
	if schema.Root == nil {
		_, sc := ConvertInitial(ex.data)
		ex.schema = sc
	} else {
		ex.schema = schema.Clone()
	}

	for _, cmd := range cmds {
		switch cmd.Kind {
		case "insert":
			val, err := state.ParseJSON(cmd.Body)
			if err != nil || val.Kind != state.KindObject {
				ex.addIssue("parse", nil, "VariableInsert 内容必须是对象")
				continue
			}
			ex.applyInsertObj(nil, ex.data, ex.schema.Root, val, false)
		case "edit":
			val, err := state.ParseJSON(cmd.Body)
			if err != nil || val.Kind != state.KindObject {
				ex.addIssue("parse", nil, "VariableEdit 内容必须是对象")
				continue
			}
			ex.applyEditObj(nil, ex.data, ex.schema.Root, val)
		case "delete":
			val, err := state.ParseJSON(cmd.Body)
			if err != nil || val.Kind != state.KindObject {
				ex.addIssue("parse", nil, "VariableDelete 内容必须是对象")
				continue
			}
			if len(val.Fields) == 0 {
				ex.addIssue("delete", nil, "不能删除根节点")
				continue
			}
			ex.applyDeleteObj(nil, ex.data, ex.schema.Root, val)
		case "patch":
			val, err := state.ParseJSON(cmd.Body)
			if err != nil || val.Kind != state.KindArray {
				ex.addIssue("parse", nil, "VariablePatch 内容必须是数组")
				continue
			}
			for _, item := range val.Array {
				ex.applyPatchItem(item)
			}
		default:
			ex.addIssue("unsupported", nil, "不支持的指令类型："+cmd.Kind)
		}
	}
	return ex.data, ex.schema, ex.ops, ex.issues
}

func (ex *executor) addIssue(kind string, segs []string, reason string) {
	ex.issues = append(ex.issues, Issue{
		Kind:   kind,
		Path:   formatIssuePath(segs),
		Reason: reason,
	})
}

func (ex *executor) runOp(kind string, segs []string, op state.PatchOp) bool {
	newData, newSchema, results := state.Apply(ex.data, ex.schema, []state.PatchOp{op})
	if len(results) == 0 || !results[0].OK {
		msg := "操作失败"
		if len(results) > 0 && results[0].Message != "" {
			msg = results[0].Message
		}
		ex.addIssue(kind, segs, msg)
		return false
	}
	ex.data = newData
	ex.schema = newSchema
	ex.ops = append(ex.ops, op)
	return true
}

func (ex *executor) ensureNodeAt(segs []string) *state.Node {
	cur := ex.schema.Root
	for _, s := range segs {
		if cur == nil {
			return nil
		}
		if cur.Properties != nil {
			cur = cur.Properties[s]
		} else {
			cur = nil
		}
	}
	return cur
}

func (ex *executor) ensureChildNode(parentNode *state.Node, key string) *state.Node {
	if parentNode == nil || parentNode.Properties == nil {
		return nil
	}
	return parentNode.Properties[key]
}

func (ex *executor) setChildNode(parentSegs []string, key string, node *state.Node) {
	parentNode := ex.ensureNodeAt(parentSegs)
	if parentNode == nil {
		return
	}
	if parentNode.Properties == nil {
		parentNode.Properties = make(map[string]*state.Node)
	}
	parentNode.Properties[key] = node
	if !slices.Contains(parentNode.Order, key) {
		parentNode.Order = append(parentNode.Order, key)
	}
}

func (ex *executor) applyInsertObj(segs []string, curVal *state.OrderedValue, curNode *state.Node, patch *state.OrderedValue, noInsertAll bool) {
	if patch == nil || patch.Kind != state.KindObject {
		return
	}
	if curNode != nil && curNode.Template != nil && len(bytes.TrimSpace(curNode.Template)) == 0 {
		curNode.Template = nil
	}
	// Apply $meta and $template first at this level.
	if metaVal, ok := patch.Get("$meta"); ok && metaVal.Kind == state.KindObject && curNode != nil {
		if applyMetaToNode(curNode, metaVal, true) {
			noInsertAll = true
		}
	}
	if tplVal, ok := patch.Get("$template"); ok && curNode != nil {
		if len(bytes.TrimSpace(curNode.Template)) == 0 {
			if rawTpl, err := tplVal.MarshalJSON(); err == nil {
				curNode.Template = json.RawMessage(rawTpl)
			}
		} else {
			ex.addIssue("insert", appendSeg(segs, "$template"), "路径已存在")
		}
	}

	for _, f := range patch.Fields {
		if f.Key == "$meta" || f.Key == "$template" {
			continue
		}
		childSegs := appendSeg(segs, f.Key)
		// Re-fetch current value/node in case previous sibling replaced schema/data.
		liveVal, liveNode := ex.getRawAt(segs)
		if liveVal == nil || liveVal.Kind != state.KindObject {
			ex.addIssue("insert", childSegs, "父节点不是对象")
			continue
		}
		if liveNode == nil {
			liveNode = curNode
		}
		if existing, exists := liveVal.Get(f.Key); exists {
			if existing.Kind == state.KindObject && f.Value.Kind == state.KindObject {
				childNode := ex.ensureChildNode(liveNode, f.Key)
				ex.applyInsertObj(childSegs, existing, childNode, f.Value, noInsertAll)
			} else {
				ex.addIssue("insert", childSegs, "路径已存在")
			}
			continue
		}
		if noInsertAll || (liveNode != nil && !liveNode.Extensible) {
			ex.addIssue("insert", childSegs, fmt.Sprintf("路径 %q 不存在且父节点不可扩展", formatIssuePath(childSegs)))
			continue
		}
		rawToInsert := f.Value.Clone()
		if rawToInsert.Kind == state.KindObject && liveNode != nil && len(bytes.TrimSpace(liveNode.Template)) > 0 {
			if tplVal, err := state.ParseJSON(liveNode.Template); err == nil && tplVal.Kind == state.KindObject {
				rawToInsert = mergeERATemplate(tplVal, rawToInsert)
			}
		}
		cleanVal, childNode := convertNode(rawToInsert, noInsertAll)
		rawJSON, err := cleanVal.MarshalJSON()
		if err != nil {
			ex.addIssue("insert", childSegs, "JSON 序列化失败")
			continue
		}
		op := state.PatchOp{Op: "set", Path: formatStatePath(childSegs), Value: rawJSON}
		if ex.runOp("insert", childSegs, op) {
			ex.setChildNode(segs, f.Key, childNode)
		}
	}
}

// mergeERATemplate merges override onto tpl (objects recurse, arrays and scalars replace).
func mergeERATemplate(tpl, override *state.OrderedValue) *state.OrderedValue {
	if tpl == nil || tpl.Kind != state.KindObject || override == nil || override.Kind != state.KindObject {
		return override.Clone()
	}
	out := tpl.Clone()
	for _, f := range override.Fields {
		if existing, ok := out.Get(f.Key); ok && existing.Kind == state.KindObject && f.Value.Kind == state.KindObject {
			out.Set(f.Key, mergeERATemplate(existing, f.Value))
		} else {
			out.Set(f.Key, f.Value.Clone())
		}
	}
	return out
}

func (ex *executor) applyEditObj(segs []string, curVal *state.OrderedValue, curNode *state.Node, patch *state.OrderedValue) {
	if patch == nil || patch.Kind != state.KindObject {
		return
	}
	// Handle $meta.updatable: true before sibling edits at this level.
	if metaVal, ok := patch.Get("$meta"); ok && metaVal.Kind == state.KindObject && curNode != nil {
		if u, ok := metaVal.Get("updatable"); ok && u.Kind == state.KindBool && u.Bool {
			curNode.Locked = false
		}
		if ui, ok := metaVal.Get("unInsertAble"); ok && ui.Kind == state.KindString {
			switch ui.Str {
			case "self":
				curNode.Extensible = false
			case "all":
				curNode.Extensible = false
				setSubtreeExtensible(curNode, false)
			}
		}
	}

	for _, f := range patch.Fields {
		if f.Key == "$meta" {
			continue
		}
		childSegs := appendSeg(segs, f.Key)
		liveVal, liveNode := ex.getRawAt(segs)
		if liveVal == nil || liveVal.Kind != state.KindObject {
			ex.addIssue("edit", childSegs, "路径不存在")
			continue
		}
		existing, exists := liveVal.Get(f.Key)
		if !exists {
			ex.addIssue("edit", childSegs, "路径不存在")
			continue
		}
		if isExprObject(f.Value) {
			ex.addIssue("edit", childSegs, "$expr 暂不支持")
			continue
		}
		if f.Value.Kind == state.KindObject {
			if existing.Kind != state.KindObject {
				ex.addIssue("edit", childSegs, "路径不存在")
				continue
			}
			childNode := ex.ensureChildNode(liveNode, f.Key)
			ex.applyEditObj(childSegs, existing, childNode, f.Value)
			continue
		}
		// Leaf value (or array replacing wholesale).
		valToSet := f.Value.Clone()
		if f.Value.Kind == state.KindString {
			if opSym, rhs, ok := parseIncrementalOp(f.Value.Str); ok {
				if curNum, isNum := toPlainNumber(existing); isNum {
					res, err := evalIncremental(curNum, opSym, rhs)
					if err != nil {
						ex.addIssue("edit", childSegs, err.Error())
						continue
					}
					valToSet = state.NewNumber(formatNumber(res))
				}
			}
		}
		rawJSON, err := valToSet.MarshalJSON()
		if err != nil {
			ex.addIssue("edit", childSegs, "JSON 序列化失败")
			continue
		}
		ex.runOp("edit", childSegs, state.PatchOp{
			Op:    "set",
			Path:  formatStatePath(childSegs),
			Value: rawJSON,
		})
	}
}

func (ex *executor) applyDeleteObj(segs []string, curVal *state.OrderedValue, curNode *state.Node, patch *state.OrderedValue) {
	if patch == nil || patch.Kind != state.KindObject {
		return
	}
	clearChildrenAfter := false
	if metaVal, ok := patch.Get("$meta"); ok && metaVal.Kind == state.KindObject && curNode != nil {
		if unlocksNecessary(metaVal) {
			if curNode.NoDelete == "children" {
				clearChildrenAfter = true
			} else {
				curNode.NoDelete = ""
			}
		}
	}

	for _, f := range patch.Fields {
		if f.Key == "$meta" {
			continue
		}
		childSegs := appendSeg(segs, f.Key)
		liveVal, liveNode := ex.getRawAt(segs)
		if liveVal == nil || liveVal.Kind != state.KindObject {
			ex.addIssue("delete", childSegs, "路径不存在")
			continue
		}
		existing, exists := liveVal.Get(f.Key)
		if !exists {
			ex.addIssue("delete", childSegs, "路径不存在")
			continue
		}
		if f.Value.Kind == state.KindObject && len(f.Value.Fields) > 0 {
			if existing.Kind != state.KindObject {
				ex.addIssue("delete", childSegs, "路径不存在")
				continue
			}
			childNode := ex.ensureChildNode(liveNode, f.Key)
			ex.applyDeleteObj(childSegs, existing, childNode, f.Value)
			continue
		}
		ex.runOp("delete", childSegs, state.PatchOp{
			Op:   "remove",
			Path: formatStatePath(childSegs),
		})
	}

	if clearChildrenAfter {
		if liveNode := ex.ensureNodeAt(segs); liveNode != nil {
			liveNode.NoDelete = ""
		}
	}
}

func unlocksNecessary(meta *state.OrderedValue) bool {
	if meta == nil || meta.Kind != state.KindObject {
		return false
	}
	if len(meta.Fields) == 0 {
		return true
	}
	if nec, ok := meta.Get("necessary"); ok && nec.Kind == state.KindObject && len(nec.Fields) == 0 {
		return true
	}
	return false
}

func (ex *executor) applyPatchItem(item *state.OrderedValue) {
	if item == nil || item.Kind != state.KindObject {
		ex.addIssue("patch", nil, "Patch 操作必须是对象")
		return
	}
	opVal, _ := item.Get("op")
	if opVal == nil || opVal.Kind != state.KindString {
		ex.addIssue("patch", nil, "Patch 操作缺少 op 字段")
		return
	}
	opName := strings.ToLower(strings.TrimSpace(opVal.Str))
	if opName == "test" {
		ex.addIssue("unsupported", nil, "不支持的 Patch 操作：test")
		return
	}

	getPathField := func(name string) (string, bool) {
		v, ok := item.Get(name)
		if !ok || v.Kind != state.KindString {
			return "", false
		}
		return v.Str, true
	}

	switch opName {
	case "replace", "set", "update":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, opName+" 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		val, ok := item.Get("value")
		if !ok {
			ex.addIssue("patch", segs, opName+" 缺少 value")
			return
		}
		ex.patchSet(segs, val)

	case "insert", "add":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, opName+" 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		val, ok := item.Get("value")
		if !ok {
			ex.addIssue("patch", segs, opName+" 缺少 value")
			return
		}
		parentSegs := segs[:len(segs)-1]
		last := segs[len(segs)-1]
		parentVal, _ := ex.getRawAt(parentSegs)
		if parentVal != nil && parentVal.Kind == state.KindArray {
			cleanVal, _ := convertNode(val, false)
			rawJSON, _ := cleanVal.MarshalJSON()
			pop := state.PatchOp{
				Op:    "assign",
				Path:  formatStatePath(parentSegs),
				Value: rawJSON,
			}
			if last != "-" {
				idx, err := strconv.Atoi(last)
				if err != nil {
					ex.addIssue("patch", segs, "数组下标无效："+last)
					return
				}
				pop.Key = json.RawMessage(strconv.Itoa(idx))
			}
			ex.runOp("patch", segs, pop)
			return
		}
		ex.patchSet(segs, val)

	case "remove", "delete", "unset":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, opName+" 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		ex.runOp("patch", segs, state.PatchOp{
			Op:   "remove",
			Path: formatStatePath(segs),
		})

	case "delta", "increment", "inc":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, opName+" 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		val, ok := item.Get("value")
		if !ok {
			ex.addIssue("patch", segs, opName+" 缺少 value")
			return
		}
		if val.Kind == state.KindNumber {
			rawJSON, _ := val.MarshalJSON()
			ex.runOp("patch", segs, state.PatchOp{Op: "add", Path: formatStatePath(segs), Value: rawJSON})
			return
		}
		if val.Kind == state.KindString {
			if opSym, rhs, ok := parseIncrementalOp(val.Str); ok {
				if opSym == "+=" || opSym == "-=" {
					delta := rhs
					if opSym == "-=" {
						delta = -delta
					}
					ex.runOp("patch", segs, state.PatchOp{Op: "add", Path: formatStatePath(segs), Value: json.RawMessage(formatNumber(delta))})
					return
				}
				curVal, _ := ex.getRawAt(segs)
				curNum, isNum := toPlainNumber(curVal)
				if !isNum {
					ex.addIssue("patch", segs, "当前值不是数字")
					return
				}
				res, err := evalIncremental(curNum, opSym, rhs)
				if err != nil {
					ex.addIssue("patch", segs, err.Error())
					return
				}
				ex.runOp("patch", segs, state.PatchOp{Op: "set", Path: formatStatePath(segs), Value: json.RawMessage(formatNumber(res))})
				return
			}
			if f, err := strconv.ParseFloat(strings.TrimSpace(val.Str), 64); err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
				ex.runOp("patch", segs, state.PatchOp{Op: "add", Path: formatStatePath(segs), Value: json.RawMessage(formatNumber(f))})
				return
			}
		}
		ex.addIssue("patch", segs, "delta 的 value 必须是数字或增量表达式")

	case "toggle":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, "toggle 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		curVal, _ := ex.getRawAt(segs)
		if curVal == nil {
			ex.addIssue("patch", segs, "路径不存在")
			return
		}
		if curVal.Kind != state.KindBool {
			ex.addIssue("patch", segs, "toggle 目标不是布尔值")
			return
		}
		next := "true"
		if curVal.Bool {
			next = "false"
		}
		ex.runOp("patch", segs, state.PatchOp{Op: "set", Path: formatStatePath(segs), Value: json.RawMessage(next)})

	case "append":
		rawPath, ok := getPathField("path")
		if !ok {
			ex.addIssue("patch", nil, "append 缺少 path")
			return
		}
		segs, err := parseERAPatchPath(rawPath)
		if err != nil || len(segs) == 0 {
			ex.addIssue("patch", nil, "无效路径："+rawPath)
			return
		}
		if containsMetaSegment(segs) {
			ex.addIssue("patch", segs, "Patch 不能修改 $meta")
			return
		}
		val, ok := item.Get("value")
		if !ok {
			ex.addIssue("patch", segs, "append 缺少 value")
			return
		}
		curVal, _ := ex.getRawAt(segs)
		if curVal == nil {
			ex.addIssue("patch", segs, "路径不存在")
			return
		}
		switch curVal.Kind {
		case state.KindString:
			if val.Kind != state.KindString {
				ex.addIssue("patch", segs, "向文本 append 的 value 必须是字符串")
				return
			}
			merged := state.NewString(curVal.Str + val.Str)
			rawJSON, _ := merged.MarshalJSON()
			ex.runOp("patch", segs, state.PatchOp{Op: "set", Path: formatStatePath(segs), Value: rawJSON})
		case state.KindArray:
			cleanVal, _ := convertNode(val, false)
			rawJSON, _ := cleanVal.MarshalJSON()
			ex.runOp("patch", segs, state.PatchOp{Op: "assign", Path: formatStatePath(segs), Value: rawJSON})
		default:
			ex.addIssue("patch", segs, "append 仅支持文本或数组")
		}

	case "move", "rename":
		rawFrom, okFrom := getPathField("from")
		rawTo, okTo := getPathField("to")
		if !okTo {
			rawTo, okTo = getPathField("path")
		}
		if !okFrom || !okTo {
			ex.addIssue("patch", nil, opName+" 缺少 from 或 to")
			return
		}
		fromSegs, err := parseERAPatchPath(rawFrom)
		if err != nil || len(fromSegs) == 0 {
			ex.addIssue("patch", nil, "无效源路径："+rawFrom)
			return
		}
		toSegs, err := parseERAPatchPath(rawTo)
		if err != nil || len(toSegs) == 0 {
			ex.addIssue("patch", nil, "无效目标路径："+rawTo)
			return
		}
		if containsMetaSegment(fromSegs) || containsMetaSegment(toSegs) {
			ex.addIssue("patch", toSegs, "Patch 不能修改 $meta")
			return
		}
		snapData := ex.data.Clone()
		snapSchema := ex.schema.Clone()
		snapOpsLen := len(ex.ops)

		srcVal, _ := ex.getRawAt(fromSegs)
		if srcVal == nil {
			ex.addIssue("patch", fromSegs, "源路径不存在")
			return
		}
		if !ex.patchSet(toSegs, srcVal.Clone()) {
			ex.data = snapData
			ex.schema = snapSchema
			ex.ops = ex.ops[:snapOpsLen]
			return
		}
		if !ex.runOp("patch", fromSegs, state.PatchOp{Op: "remove", Path: formatStatePath(fromSegs)}) {
			ex.data = snapData
			ex.schema = snapSchema
			ex.ops = ex.ops[:snapOpsLen]
			return
		}

	case "copy":
		rawFrom, okFrom := getPathField("from")
		rawTo, okTo := getPathField("to")
		if !okTo {
			rawTo, okTo = getPathField("path")
		}
		if !okFrom || !okTo {
			ex.addIssue("patch", nil, "copy 缺少 from 或 to")
			return
		}
		fromSegs, err := parseERAPatchPath(rawFrom)
		if err != nil || len(fromSegs) == 0 {
			ex.addIssue("patch", nil, "无效源路径："+rawFrom)
			return
		}
		toSegs, err := parseERAPatchPath(rawTo)
		if err != nil || len(toSegs) == 0 {
			ex.addIssue("patch", nil, "无效目标路径："+rawTo)
			return
		}
		if containsMetaSegment(fromSegs) || containsMetaSegment(toSegs) {
			ex.addIssue("patch", toSegs, "Patch 不能修改 $meta")
			return
		}
		snapData := ex.data.Clone()
		snapSchema := ex.schema.Clone()
		snapOpsLen := len(ex.ops)

		srcVal, _ := ex.getRawAt(fromSegs)
		if srcVal == nil {
			ex.addIssue("patch", fromSegs, "源路径不存在")
			return
		}
		if !ex.patchSet(toSegs, srcVal.Clone()) {
			ex.data = snapData
			ex.schema = snapSchema
			ex.ops = ex.ops[:snapOpsLen]
			return
		}

	default:
		ex.addIssue("patch", nil, "不支持的 Patch 操作："+opName)
	}
}

func (ex *executor) patchSet(segs []string, val *state.OrderedValue) bool {
	// Ensure missing parent objects exist.
	for i := 1; i < len(segs); i++ {
		prefix := segs[:i]
		existing, _ := ex.getRawAt(prefix)
		if existing == nil {
			if !ex.runOp("patch", prefix, state.PatchOp{Op: "set", Path: formatStatePath(prefix), Value: json.RawMessage(`{}`)}) {
				return false
			}
			ex.setChildNode(prefix[:len(prefix)-1], prefix[len(prefix)-1], &state.Node{Type: "object", Extensible: true, Properties: map[string]*state.Node{}})
		}
	}

	parentSegs := segs[:len(segs)-1]
	last := segs[len(segs)-1]
	parentVal, parentNode := ex.getRawAt(parentSegs)
	rawToSet := val.Clone()
	existing, _ := ex.getRawAt(segs)
	if existing == nil && rawToSet.Kind == state.KindObject && parentNode != nil && len(bytes.TrimSpace(parentNode.Template)) > 0 {
		if tplVal, err := state.ParseJSON(parentNode.Template); err == nil && tplVal.Kind == state.KindObject {
			rawToSet = mergeERATemplate(tplVal, rawToSet)
		}
	}
	cleanVal, newNode := convertNode(rawToSet, false)
	rawJSON, err := cleanVal.MarshalJSON()
	if err != nil {
		ex.addIssue("patch", segs, "JSON 序列化失败")
		return false
	}
	// ERA Patch replace/set may change a field's type (e.g. string -> object).
	// Relax the existing node's type only when it is not locked (and has no locked descendants).
	var savedSchema state.Schema
	typeRelaxed := false
	var prevNoDelete string
	var prevTemplate json.RawMessage
	if existing != nil {
		if _, existingNode := ex.getRawAt(segs); existingNode != nil {
			prevNoDelete = existingNode.NoDelete
			if len(existingNode.Template) > 0 {
				prevTemplate = append(json.RawMessage(nil), existingNode.Template...)
			}
			if existingNode.Type != "" && existingNode.Type != newNode.Type && !nodeHasLocked(existingNode) {
				savedSchema = ex.schema.Clone()
				existingNode.Type = "any"
				typeRelaxed = true
			}
		}
	}
	if !ex.runOp("patch", segs, state.PatchOp{Op: "set", Path: formatStatePath(segs), Value: rawJSON}) {
		if typeRelaxed {
			ex.schema = savedSchema
		}
		return false
	}
	if parentVal != nil && parentVal.Kind == state.KindObject {
		if newNode.NoDelete == "" && prevNoDelete != "" {
			newNode.NoDelete = prevNoDelete
		}
		if len(newNode.Template) == 0 && len(prevTemplate) > 0 {
			newNode.Template = prevTemplate
		}
		ex.setChildNode(parentSegs, last, newNode)
	}
	return true
}

func nodeHasLocked(n *state.Node) bool {
	if n == nil {
		return false
	}
	if n.Locked {
		return true
	}
	for _, c := range n.Properties {
		if nodeHasLocked(c) {
			return true
		}
	}
	return nodeHasLocked(n.Items)
}

func (ex *executor) getRawAt(segs []string) (*state.OrderedValue, *state.Node) {
	curVal := ex.data
	curNode := ex.schema.Root
	for _, seg := range segs {
		if curVal == nil {
			return nil, nil
		}
		switch curVal.Kind {
		case state.KindObject:
			next, ok := curVal.Get(seg)
			if !ok {
				return nil, nil
			}
			curVal = next
			if curNode != nil && curNode.Properties != nil {
				curNode = curNode.Properties[seg]
			} else {
				curNode = nil
			}
		case state.KindArray:
			idx, err := strconv.Atoi(seg)
			if err != nil || idx < 0 || idx >= len(curVal.Array) {
				return nil, nil
			}
			curVal = curVal.Array[idx]
			if curNode != nil {
				curNode = curNode.Items
			}
		default:
			return nil, nil
		}
	}
	return curVal, curNode
}

func parseERAPatchPath(raw string) ([]string, error) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return nil, fmt.Errorf("empty path")
	}
	var segs []string
	if strings.HasPrefix(s, "/") {
		parts := strings.Split(s[1:], "/")
		for _, p := range parts {
			p = strings.ReplaceAll(p, "~1", "/")
			p = strings.ReplaceAll(p, "~0", "~")
			sub := splitBracketSubscripts(p)
			segs = append(segs, sub...)
		}
	} else {
		dotParts := strings.Split(s, ".")
		for _, p := range dotParts {
			if p == "" {
				continue
			}
			segs = append(segs, splitBracketSubscripts(p)...)
		}
	}
	if len(segs) > 0 && segs[0] == "stat_data" {
		segs = segs[1:]
	}
	return segs, nil
}

func splitBracketSubscripts(seg string) []string {
	var out []string
	rest := seg
	for {
		lb := strings.IndexByte(rest, '[')
		if lb < 0 {
			if rest != "" {
				out = append(out, rest)
			}
			break
		}
		if lb > 0 {
			out = append(out, rest[:lb])
		}
		rb := strings.IndexByte(rest[lb+1:], ']')
		if rb < 0 {
			out = append(out, rest[lb:])
			break
		}
		inside := strings.TrimSpace(rest[lb+1 : lb+1+rb])
		if len(inside) >= 2 && ((inside[0] == '"' && inside[len(inside)-1] == '"') || (inside[0] == '\'' && inside[len(inside)-1] == '\'')) {
			inside = inside[1 : len(inside)-1]
		}
		out = append(out, inside)
		rest = rest[lb+1+rb+1:]
	}
	return out
}

func containsMetaSegment(segs []string) bool {
	for _, s := range segs {
		if s == "$meta" {
			return true
		}
	}
	return false
}

func appendSeg(segs []string, s string) []string {
	out := make([]string, len(segs)+1)
	copy(out, segs)
	out[len(segs)] = s
	return out
}

func formatIssuePath(segs []string) string {
	return strings.Join(segs, ".")
}

func formatStatePath(segs []string) string {
	var b strings.Builder
	for i, s := range segs {
		if isDigits(s) {
			b.WriteByte('[')
			b.WriteString(s)
			b.WriteByte(']')
			continue
		}
		if strings.ContainsAny(s, ".[]\"'") || s == "" {
			b.WriteString(`["`)
			b.WriteString(s)
			b.WriteString(`"]`)
			continue
		}
		if i > 0 {
			b.WriteByte('.')
		}
		b.WriteString(s)
	}
	return b.String()
}

func isDigits(s string) bool {
	if s == "" {
		return false
	}
	for i := 0; i < len(s); i++ {
		if s[i] < '0' || s[i] > '9' {
			return false
		}
	}
	return true
}

func isExprObject(v *state.OrderedValue) bool {
	if v == nil || v.Kind != state.KindObject || len(v.Fields) != 1 {
		return false
	}
	return v.Fields[0].Key == "$expr" && v.Fields[0].Value != nil && v.Fields[0].Value.Kind == state.KindString
}

func parseIncrementalOp(s string) (op string, rhs float64, ok bool) {
	trimmed := strings.TrimSpace(s)
	for _, prefix := range []string{"+=", "-=", "*=", "/="} {
		if strings.HasPrefix(trimmed, prefix) {
			numStr := strings.TrimSpace(trimmed[len(prefix):])
			f, err := strconv.ParseFloat(numStr, 64)
			if err != nil || math.IsNaN(f) || math.IsInf(f, 0) {
				return "", 0, false
			}
			return prefix, f, true
		}
	}
	return "", 0, false
}

func evalIncremental(cur float64, op string, rhs float64) (float64, error) {
	var res float64
	switch op {
	case "+=":
		res = cur + rhs
	case "-=":
		res = cur - rhs
	case "*=":
		res = cur * rhs
	case "/=":
		if rhs == 0 {
			return 0, fmt.Errorf("除以 0")
		}
		res = cur / rhs
	default:
		return 0, fmt.Errorf("未知运算 %s", op)
	}
	if math.IsNaN(res) || math.IsInf(res, 0) {
		return 0, fmt.Errorf("计算结果不是有限数字")
	}
	return res, nil
}

func toPlainNumber(v *state.OrderedValue) (float64, bool) {
	if v == nil {
		return 0, false
	}
	switch v.Kind {
	case state.KindNumber:
		f, err := strconv.ParseFloat(v.Number, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case state.KindString:
		s := strings.TrimSpace(v.Str)
		if s == "" {
			return 0, false
		}
		f, err := strconv.ParseFloat(s, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	default:
		return 0, false
	}
}

func formatNumber(f float64) string {
	if f == 0 {
		return "0"
	}
	return strconv.FormatFloat(f, 'f', -1, 64)
}
