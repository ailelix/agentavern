package state

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"slices"
	"strconv"
	"strings"
)

// OpResult reports the outcome of applying one PatchOp to state.
type OpResult struct {
	Op      PatchOp
	OK      bool
	Message string
}

type pathSeg struct {
	key     string
	index   int
	isIndex bool
}

// Apply clones data and schema, applies ops in order (skipping failed ops), and returns
// the updated data, updated schema, and per-op results.
func Apply(data *OrderedValue, schema Schema, ops []PatchOp) (*OrderedValue, Schema, []OpResult) {
	if data == nil {
		data = NewObject()
	} else {
		data = data.Clone()
	}
	sc := cloneSchema(schema)
	if sc.Root == nil {
		sc = Infer(data)
	}

	results := make([]OpResult, len(ops))
	for i, op := range ops {
		msg, err := applyOne(data, sc.Root, op)
		if err != nil {
			results[i] = OpResult{Op: op, OK: false, Message: err.Error()}
		} else {
			results[i] = OpResult{Op: op, OK: true, Message: msg}
		}
	}
	return data, sc, results
}

// GetAt resolves path on data and schema, unwrapping Described tuples to their inner value.
func GetAt(data *OrderedValue, schema Schema, path string) (*OrderedValue, *Node, error) {
	if strings.TrimSpace(path) == "" {
		return data, schema.Root, nil
	}
	segs, err := parsePath(path)
	if err != nil {
		return nil, nil, err
	}
	curVal := data
	curNode := schema.Root
	for _, seg := range segs {
		curVal, curNode = unwrapDescribed(curVal, curNode)
		if curVal == nil {
			return nil, nil, fmt.Errorf("路径 %q 不存在", path)
		}
		switch curVal.Kind {
		case KindObject:
			key := seg.key
			if seg.isIndex {
				key = strconv.Itoa(seg.index)
			}
			v, ok := curVal.Get(key)
			if !ok {
				return nil, nil, fmt.Errorf("路径 %q 中的键 %q 不存在", path, key)
			}
			curVal = v
			if curNode != nil && curNode.Properties != nil {
				curNode = curNode.Properties[key]
			} else {
				curNode = nil
			}
		case KindArray:
			idx, ok := segIndex(seg)
			if !ok || idx < 0 || idx >= len(curVal.Array) {
				return nil, nil, fmt.Errorf("路径 %q 中的数组下标越界", path)
			}
			curVal = curVal.Array[idx]
			if curNode != nil {
				curNode = curNode.Items
			}
		default:
			return nil, nil, fmt.Errorf("路径 %q 的中间节点不是对象或数组", path)
		}
	}
	val, node := unwrapDescribed(curVal, curNode)
	return val, node, nil
}

func applyOne(rootVal *OrderedValue, rootNode *Node, op PatchOp) (string, error) {
	segs, err := parsePath(op.Path)
	if err != nil {
		return "", err
	}

	switch op.Op {
	case "set":
		if len(segs) == 0 {
			return "", errors.New("set 不支持空路径")
		}
		if isPathLocked(rootVal, rootNode, segs) {
			return "", fmt.Errorf("路径 %q 受保护，不可修改", op.Path)
		}
		newVal, err := parsePatchJSON(op.Value)
		if err != nil {
			return "", fmt.Errorf("无效的 value：%w", err)
		}
		parentVal, parentNode, err := resolveNode(rootVal, rootNode, segs[:len(segs)-1])
		if err != nil {
			return "", err
		}
		last := segs[len(segs)-1]
		return applySet(parentVal, parentNode, last, newVal, op.Path)

	case "add":
		if len(segs) == 0 {
			return "", errors.New("add 不支持空路径")
		}
		if isPathLocked(rootVal, rootNode, segs) {
			return "", fmt.Errorf("路径 %q 受保护，不可修改", op.Path)
		}
		deltaVal, err := parsePatchJSON(op.Value)
		if err != nil {
			return "", fmt.Errorf("无效的 value：%w", err)
		}
		delta, ok := toNumber(deltaVal)
		if !ok {
			return "", errors.New("add 的 value 必须是数字")
		}
		targetVal, targetNode, err := resolveRawNode(rootVal, rootNode, segs)
		if err != nil {
			return "", err
		}
		innerVal, innerNode := unwrapDescribed(targetVal, targetNode)
		if innerNode != nil && innerNode.Type != "" && innerNode.Type != "number" && innerNode.Type != "any" {
			return "", fmt.Errorf("路径 %q 类型为 %s，不支持 add", op.Path, innerNode.Type)
		}
		cur, ok := toNumber(innerVal)
		if !ok {
			return "", fmt.Errorf("路径 %q 当前值不是数字", op.Path)
		}
		sum := cur + delta
		if math.IsNaN(sum) || math.IsInf(sum, 0) {
			return "", errors.New("add 计算结果超出范围")
		}
		numVal := NewNumber(formatNumber(sum))
		constrained, clampNote, err := applyNodeConstraints(numVal, innerNode)
		if err != nil {
			return "", fmt.Errorf("路径 %q %w", op.Path, err)
		}
		setUnwrapped(targetVal, targetNode, constrained)
		if clampNote != "" {
			return fmt.Sprintf("已更新 %s 为 %s（%s）", op.Path, constrained.Number, clampNote), nil
		}
		return fmt.Sprintf("已更新 %s 为 %s", op.Path, constrained.Number), nil

	case "assign":
		if isPathLocked(rootVal, rootNode, segs) {
			return "", fmt.Errorf("路径 %q 受保护，不可修改", op.Path)
		}
		targetVal, targetNode, err := resolveRawNode(rootVal, rootNode, segs)
		if err != nil {
			return "", err
		}
		return applyAssign(targetVal, targetNode, op)

	case "remove":
		return applyRemove(rootVal, rootNode, segs, op)

	default:
		return "", fmt.Errorf("不支持的操作 %q", op.Op)
	}
}

func applySet(parentRaw *OrderedValue, parentNode *Node, last pathSeg, newVal *OrderedValue, fullPath string) (string, error) {
	parentVal, pNode := unwrapDescribed(parentRaw, parentNode)
	if parentVal == nil {
		return "", fmt.Errorf("路径 %q 的父节点不存在", fullPath)
	}

	switch parentVal.Kind {
	case KindObject:
		key := last.key
		if last.isIndex {
			key = strconv.Itoa(last.index)
		}
		existing, exists := parentVal.Get(key)
		if exists {
			var childNode *Node
			if pNode != nil && pNode.Properties != nil {
				childNode = pNode.Properties[key]
			}
			if hasLockedNode(childNode) {
				return "", fmt.Errorf("路径 %q 受保护，不可修改", fullPath)
			}
			coerced, clampNote, err := coerceForNodeWithNote(newVal, childNode)
			if err != nil {
				return "", fmt.Errorf("路径 %q %w", fullPath, err)
			}
			if childNode != nil && childNode.Described && existing.Kind == KindArray && len(existing.Array) == 2 {
				existing.Array[0] = coerced
			} else {
				parentVal.Set(key, coerced)
			}
			if clampNote != "" {
				return fmt.Sprintf("已设置 %s（%s）", fullPath, clampNote), nil
			}
			return fmt.Sprintf("已设置 %s", fullPath), nil
		}

		if pNode == nil || !pNode.Extensible {
			return "", fmt.Errorf("路径 %q 不存在且父节点不可扩展", fullPath)
		}
		parentVal.Set(key, newVal)
		if pNode.Properties == nil {
			pNode.Properties = make(map[string]*Node)
		}
		if !slices.Contains(pNode.Order, key) {
			pNode.Order = append(pNode.Order, key)
		}
		pNode.Properties[key] = inferPlain(newVal)
		return fmt.Sprintf("已新建并设置 %s", fullPath), nil

	case KindArray:
		idx, ok := segIndex(last)
		if !ok || idx < 0 {
			return "", fmt.Errorf("路径 %q 需要合法数组下标", fullPath)
		}
		if idx < len(parentVal.Array) {
			itemNode := (*Node)(nil)
			if pNode != nil {
				itemNode = pNode.Items
			}
			existing := parentVal.Array[idx]
			coerced, clampNote, err := coerceForNodeWithNote(newVal, itemNode)
			if err != nil {
				return "", fmt.Errorf("路径 %q %w", fullPath, err)
			}
			if itemNode != nil && itemNode.Described && existing.Kind == KindArray && len(existing.Array) == 2 {
				existing.Array[0] = coerced
			} else {
				parentVal.Array[idx] = coerced
			}
			if clampNote != "" {
				return fmt.Sprintf("已设置 %s（%s）", fullPath, clampNote), nil
			}
			return fmt.Sprintf("已设置 %s", fullPath), nil
		}
		if idx == len(parentVal.Array) && pNode != nil && pNode.Extensible {
			parentVal.Array = append(parentVal.Array, newVal)
			if pNode.Items == nil {
				pNode.Items = inferPlain(newVal)
			}
			return fmt.Sprintf("已追加 %s", fullPath), nil
		}
		if pNode == nil || !pNode.Extensible {
			return "", fmt.Errorf("路径 %q 不存在且父节点不可扩展", fullPath)
		}
		return "", fmt.Errorf("数组下标 %d 越界", idx)

	default:
		return "", fmt.Errorf("路径 %q 的父节点不是对象或数组", fullPath)
	}
}

func applyAssign(targetRaw *OrderedValue, targetNode *Node, op PatchOp) (string, error) {
	val, node := unwrapDescribed(targetRaw, targetNode)
	if val == nil {
		return "", fmt.Errorf("路径 %q 不存在", op.Path)
	}
	if node == nil || !node.Extensible {
		return "", fmt.Errorf("路径 %q 不可扩展，无法 assign", op.Path)
	}

	elemVal, err := parsePatchJSON(op.Value)
	if err != nil {
		return "", fmt.Errorf("无效的 value：%w", err)
	}

	switch val.Kind {
	case KindArray:
		elemVal = applyTemplateIfObject(elemVal, node.Template)
		if node.Items != nil {
			elemVal = applyTemplateIfObject(elemVal, node.Items.Template)
		}
		if hasRawValue(op.Key) {
			keyVal, err := parsePatchJSON(op.Key)
			if err != nil {
				return "", fmt.Errorf("无效的 key：%w", err)
			}
			idxF, ok := toNumber(keyVal)
			if !ok {
				return "", errors.New("数组 assign 的 key 必须是数字下标")
			}
			idx := int(idxF)
			if idx < 0 || idx > len(val.Array) {
				return "", fmt.Errorf("数组插入下标 %d 越界", idx)
			}
			val.Array = slices.Insert(val.Array, idx, elemVal)
		} else {
			val.Array = append(val.Array, elemVal)
		}
		if node.Items == nil {
			node.Items = inferPlain(elemVal)
		}
		return fmt.Sprintf("已向数组 %s 插入元素", op.Path), nil

	case KindObject:
		if hasRawValue(op.Key) {
			keyVal, err := parsePatchJSON(op.Key)
			if err != nil || keyVal.Kind != KindString {
				return "", errors.New("对象 assign 的 key 必须是字符串")
			}
			if node.Properties != nil && hasLockedNode(node.Properties[keyVal.Str]) {
				return "", fmt.Errorf("路径 %q 受保护，不可修改", op.Path)
			}
			elemVal = applyTemplateIfObject(elemVal, node.Template)
			if node.Properties != nil && node.Properties[keyVal.Str] != nil {
				elemVal = applyTemplateIfObject(elemVal, node.Properties[keyVal.Str].Template)
			}
			val.Set(keyVal.Str, elemVal)
			ensureObjectChildSchema(node, keyVal.Str, elemVal)
			return fmt.Sprintf("已在 %s 设置键 %q", op.Path, keyVal.Str), nil
		}
		if elemVal.Kind != KindObject {
			return "", errors.New("未指定 key 时，对象 assign 的 value 必须是对象")
		}
		for _, f := range elemVal.Fields {
			if node.Properties != nil && hasLockedNode(node.Properties[f.Key]) {
				return "", fmt.Errorf("路径 %q 受保护，不可修改", op.Path)
			}
		}
		for _, f := range elemVal.Fields {
			childVal := applyTemplateIfObject(f.Value, node.Template)
			val.Set(f.Key, childVal)
			ensureObjectChildSchema(node, f.Key, childVal)
		}
		return fmt.Sprintf("已合并更新对象 %s", op.Path), nil

	default:
		return "", fmt.Errorf("路径 %q 不是对象或数组，无法 assign", op.Path)
	}
}

func applyRemove(rootVal *OrderedValue, rootNode *Node, segs []pathSeg, op PatchOp) (string, error) {
	if !hasRawValue(op.Key) {
		if len(segs) == 0 {
			return "", errors.New("不能删除根节点")
		}
		parentRaw, parentNode, err := resolveRawNode(rootVal, rootNode, segs[:len(segs)-1])
		if err != nil {
			return "", err
		}
		parentVal, pNode := unwrapDescribed(parentRaw, parentNode)
		if pNode == nil || !pNode.Extensible {
			return "", fmt.Errorf("父节点不可扩展，不能删除 %q", op.Path)
		}
		last := segs[len(segs)-1]
		switch parentVal.Kind {
		case KindObject:
			key := last.key
			if last.isIndex {
				key = strconv.Itoa(last.index)
			}
			if _, ok := parentVal.Get(key); !ok {
				return "", fmt.Errorf("路径 %q 不存在", op.Path)
			}
			var childNode *Node
			if pNode.Properties != nil {
				childNode = pNode.Properties[key]
			}
			if isDeleteProtected(rootVal, rootNode, segs[:len(segs)-1], childNode) {
				return "", fmt.Errorf("路径 %q 受保护，不可删除", op.Path)
			}
			if slices.Contains(pNode.Required, key) {
				return "", fmt.Errorf("键 %q 为必需字段（Required），不能删除", key)
			}
			parentVal.Delete(key)
			deleteObjectChildSchema(pNode, key)
			return fmt.Sprintf("已删除 %s", op.Path), nil
		case KindArray:
			idx, ok := segIndex(last)
			if !ok || idx < 0 || idx >= len(parentVal.Array) {
				return "", fmt.Errorf("数组下标越界：%q", op.Path)
			}
			if isDeleteProtected(rootVal, rootNode, segs[:len(segs)-1], pNode.Items) {
				return "", fmt.Errorf("路径 %q 受保护，不可删除", op.Path)
			}
			parentVal.Array = slices.Delete(parentVal.Array, idx, idx+1)
			return fmt.Sprintf("已删除 %s", op.Path), nil
		default:
			return "", fmt.Errorf("父节点不是对象或数组：%q", op.Path)
		}
	}

	targetRaw, targetNode, err := resolveRawNode(rootVal, rootNode, segs)
	if err != nil {
		return "", err
	}
	val, node := unwrapDescribed(targetRaw, targetNode)
	if node == nil || !node.Extensible {
		return "", fmt.Errorf("路径 %q 不可扩展，无法 remove", op.Path)
	}
	keyVal, err := parsePatchJSON(op.Key)
	if err != nil {
		return "", fmt.Errorf("无效的 key：%w", err)
	}

	switch val.Kind {
	case KindArray:
		if isDeleteProtected(rootVal, rootNode, segs, node.Items) {
			return "", fmt.Errorf("路径 %q 受保护，不可删除", op.Path)
		}
		if keyVal.Kind == KindNumber {
			idxF, ok := toNumber(keyVal)
			if !ok {
				return "", errors.New("无效的数组下标")
			}
			idx := int(idxF)
			if idx < 0 || idx >= len(val.Array) {
				return "", fmt.Errorf("数组下标 %d 越界", idx)
			}
			val.Array = slices.Delete(val.Array, idx, idx+1)
			return fmt.Sprintf("已从 %s 移除下标 %d", op.Path, idx), nil
		}
		targetJSON, _ := keyVal.MarshalJSON()
		for i, el := range val.Array {
			elJSON, _ := el.MarshalJSON()
			if bytes.Equal(elJSON, targetJSON) {
				val.Array = slices.Delete(val.Array, i, i+1)
				return fmt.Sprintf("已从 %s 移除匹配元素", op.Path), nil
			}
		}
		return "", fmt.Errorf("未在 %s 中找到要移除的元素", op.Path)

	case KindObject:
		var key string
		switch keyVal.Kind {
		case KindString:
			key = keyVal.Str
		case KindNumber:
			idxF, _ := toNumber(keyVal)
			idx := int(idxF)
			if idx < 0 || idx >= len(val.Fields) {
				return "", fmt.Errorf("对象下标 %d 越界", idx)
			}
			key = val.Fields[idx].Key
		default:
			return "", errors.New("对象 remove 的 key 必须是键名或下标")
		}
		if _, ok := val.Get(key); !ok {
			return "", fmt.Errorf("键 %q 不存在", key)
		}
		var childNode *Node
		if node.Properties != nil {
			childNode = node.Properties[key]
		}
		if isDeleteProtected(rootVal, rootNode, segs, childNode) {
			return "", fmt.Errorf("路径 %q 受保护，不可删除", op.Path)
		}
		if slices.Contains(node.Required, key) {
			return "", fmt.Errorf("键 %q 为必需字段（Required），不能删除", key)
		}
		val.Delete(key)
		deleteObjectChildSchema(node, key)
		return fmt.Sprintf("已从 %s 删除键 %q", op.Path, key), nil

	default:
		return "", fmt.Errorf("路径 %q 不是对象或数组", op.Path)
	}
}

func resolveRawNode(rootVal *OrderedValue, rootNode *Node, segs []pathSeg) (*OrderedValue, *Node, error) {
	curVal := rootVal
	curNode := rootNode
	for i, seg := range segs {
		curVal, curNode = unwrapDescribed(curVal, curNode)
		if curVal == nil {
			return nil, nil, fmt.Errorf("中间路径第 %d 段不存在", i)
		}
		switch curVal.Kind {
		case KindObject:
			key := seg.key
			if seg.isIndex {
				key = strconv.Itoa(seg.index)
			}
			next, ok := curVal.Get(key)
			if !ok {
				return nil, nil, fmt.Errorf("键 %q 不存在", key)
			}
			curVal = next
			if curNode != nil && curNode.Properties != nil {
				curNode = curNode.Properties[key]
			} else {
				curNode = nil
			}
		case KindArray:
			idx, ok := segIndex(seg)
			if !ok || idx < 0 || idx >= len(curVal.Array) {
				return nil, nil, fmt.Errorf("数组下标越界")
			}
			curVal = curVal.Array[idx]
			if curNode != nil {
				curNode = curNode.Items
			}
		default:
			return nil, nil, fmt.Errorf("中间节点不是对象或数组")
		}
	}
	return curVal, curNode, nil
}

func resolveNode(rootVal *OrderedValue, rootNode *Node, segs []pathSeg) (*OrderedValue, *Node, error) {
	return resolveRawNode(rootVal, rootNode, segs)
}

func isPathLocked(rootVal *OrderedValue, rootNode *Node, segs []pathSeg) bool {
	if rootNode == nil {
		return false
	}
	if rootNode.Locked {
		return true
	}
	curVal := rootVal
	curNode := rootNode
	for _, seg := range segs {
		curVal, curNode = unwrapDescribed(curVal, curNode)
		if curNode == nil {
			return false
		}
		if curNode.Locked {
			return true
		}
		if curVal == nil {
			return false
		}
		switch curVal.Kind {
		case KindObject:
			key := seg.key
			if seg.isIndex {
				key = strconv.Itoa(seg.index)
			}
			nextVal, ok := curVal.Get(key)
			if !ok {
				return false
			}
			curVal = nextVal
			if curNode.Properties != nil {
				curNode = curNode.Properties[key]
			} else {
				curNode = nil
			}
		case KindArray:
			idx, ok := segIndex(seg)
			if !ok || idx < 0 || idx >= len(curVal.Array) {
				return false
			}
			curVal = curVal.Array[idx]
			curNode = curNode.Items
		default:
			return false
		}
	}
	return curNode != nil && curNode.Locked
}

func hasLockedNode(n *Node) bool {
	if n == nil {
		return false
	}
	if n.Locked {
		return true
	}
	for _, child := range n.Properties {
		if hasLockedNode(child) {
			return true
		}
	}
	return hasLockedNode(n.Items)
}

func hasProtectedDescendant(n *Node) bool {
	if n == nil {
		return false
	}
	for _, child := range n.Properties {
		if nodeHasAnyProtection(child) {
			return true
		}
	}
	return nodeHasAnyProtection(n.Items)
}

func nodeHasAnyProtection(n *Node) bool {
	if n == nil {
		return false
	}
	if n.Locked || n.NoDelete != "" {
		return true
	}
	return hasProtectedDescendant(n)
}

func isDeleteProtected(rootVal *OrderedValue, rootNode *Node, parentSegs []pathSeg, targetNode *Node) bool {
	if rootNode != nil {
		if rootNode.Locked || rootNode.NoDelete == "all" {
			return true
		}
		if len(parentSegs) == 0 && rootNode.NoDelete == "children" {
			return true
		}
		curVal := rootVal
		curNode := rootNode
		for i, seg := range parentSegs {
			curVal, curNode = unwrapDescribed(curVal, curNode)
			if curNode == nil {
				break
			}
			if curVal == nil {
				break
			}
			switch curVal.Kind {
			case KindObject:
				key := seg.key
				if seg.isIndex {
					key = strconv.Itoa(seg.index)
				}
				nextVal, ok := curVal.Get(key)
				if !ok {
					curNode = nil
					break
				}
				curVal = nextVal
				if curNode.Properties != nil {
					curNode = curNode.Properties[key]
				} else {
					curNode = nil
				}
			case KindArray:
				idx, ok := segIndex(seg)
				if !ok || idx < 0 || idx >= len(curVal.Array) {
					curNode = nil
					break
				}
				curVal = curVal.Array[idx]
				curNode = curNode.Items
			default:
				curNode = nil
			}
			if curNode == nil {
				break
			}
			if curNode.Locked || curNode.NoDelete == "all" {
				return true
			}
			if i == len(parentSegs)-1 && curNode.NoDelete == "children" {
				return true
			}
		}
	}
	if targetNode != nil {
		if targetNode.Locked || targetNode.NoDelete == "self" || targetNode.NoDelete == "all" {
			return true
		}
		if hasProtectedDescendant(targetNode) {
			return true
		}
	}
	return false
}

func unwrapDescribed(val *OrderedValue, node *Node) (*OrderedValue, *Node) {
	if node != nil && node.Described && val != nil && val.Kind == KindArray && len(val.Array) == 2 {
		return val.Array[0], node
	}
	return val, node
}

func setUnwrapped(rawTarget *OrderedValue, targetNode *Node, newVal *OrderedValue) {
	if targetNode != nil && targetNode.Described && rawTarget.Kind == KindArray && len(rawTarget.Array) == 2 {
		rawTarget.Array[0] = newVal
	} else {
		*rawTarget = *newVal
	}
}

func coerceForNode(val *OrderedValue, node *Node) (*OrderedValue, error) {
	out, _, err := coerceForNodeWithNote(val, node)
	return out, err
}

func coerceForNodeWithNote(val *OrderedValue, node *Node) (*OrderedValue, string, error) {
	if node == nil {
		return val, "", nil
	}
	coerced := val
	if node.Type != "" && node.Type != "any" {
		switch node.Type {
		case "number":
			if val.Kind == KindNumber {
				coerced = val
			} else if val.Kind == KindString {
				f, err := strconv.ParseFloat(strings.TrimSpace(val.Str), 64)
				if err == nil && !math.IsNaN(f) && !math.IsInf(f, 0) {
					coerced = NewNumber(formatNumber(f))
				} else {
					return nil, "", fmt.Errorf("期望 number 类型，实际为 %s", kindName(val.Kind))
				}
			} else {
				return nil, "", fmt.Errorf("期望 number 类型，实际为 %s", kindName(val.Kind))
			}
		case "string":
			if val.Kind != KindString {
				return nil, "", fmt.Errorf("期望 string 类型，实际为 %s", kindName(val.Kind))
			}
		case "boolean":
			if val.Kind != KindBool {
				return nil, "", fmt.Errorf("期望 boolean 类型，实际为 %s", kindName(val.Kind))
			}
		case "null":
			if val.Kind != KindNull {
				return nil, "", fmt.Errorf("期望 null 类型，实际为 %s", kindName(val.Kind))
			}
		case "array":
			if val.Kind != KindArray {
				return nil, "", fmt.Errorf("期望 array 类型，实际为 %s", kindName(val.Kind))
			}
		case "object":
			if val.Kind != KindObject {
				return nil, "", fmt.Errorf("期望 object 类型，实际为 %s", kindName(val.Kind))
			}
		}
	}
	return applyNodeConstraints(coerced, node)
}

func applyNodeConstraints(val *OrderedValue, node *Node) (*OrderedValue, string, error) {
	if node == nil || val == nil {
		return val, "", nil
	}
	var clampNote string
	out := val
	if (node.Min != nil || node.Max != nil) && (node.Type == "number" || val.Kind == KindNumber) {
		if f, ok := toNumber(val); ok {
			clamped := f
			changed := false
			if node.Min != nil && clamped < *node.Min {
				clamped = *node.Min
				changed = true
			}
			if node.Max != nil && clamped > *node.Max {
				clamped = *node.Max
				changed = true
			}
			if changed {
				out = NewNumber(formatNumber(clamped))
				clampNote = fmt.Sprintf("已截断到范围 [%s, %s]", boundLabel(node.Min, "-∞"), boundLabel(node.Max, "+∞"))
			}
		}
	}
	if len(node.Enum) > 0 {
		matched := false
		for _, allowed := range node.Enum {
			if orderedMatchesEnum(out, allowed) {
				matched = true
				break
			}
		}
		if !matched {
			return nil, "", fmt.Errorf("值不在允许的枚举范围内")
		}
	}
	return out, clampNote, nil
}

func boundLabel(b *float64, fallback string) string {
	if b == nil {
		return fallback
	}
	return formatNumber(*b)
}

func orderedMatchesEnum(v *OrderedValue, allowed any) bool {
	if v == nil {
		return allowed == nil
	}
	switch a := allowed.(type) {
	case nil:
		return v.Kind == KindNull
	case bool:
		return v.Kind == KindBool && v.Bool == a
	case string:
		return v.Kind == KindString && v.Str == a
	case float64:
		f, ok := toNumber(v)
		return ok && f == a
	case int:
		f, ok := toNumber(v)
		return ok && f == float64(a)
	case int64:
		f, ok := toNumber(v)
		return ok && f == float64(a)
	default:
		return fmt.Sprint(orderedToGoValue(v)) == fmt.Sprint(allowed)
	}
}

func kindName(k ValueKind) string {
	switch k {
	case KindNull:
		return "null"
	case KindBool:
		return "boolean"
	case KindNumber:
		return "number"
	case KindString:
		return "string"
	case KindArray:
		return "array"
	case KindObject:
		return "object"
	default:
		return "unknown"
	}
}

func applyTemplateIfObject(val *OrderedValue, tpl json.RawMessage) *OrderedValue {
	if val == nil || val.Kind != KindObject || len(bytes.TrimSpace(tpl)) == 0 || string(bytes.TrimSpace(tpl)) == "null" {
		return val
	}
	tplVal, err := ParseJSON(tpl)
	if err != nil || tplVal.Kind != KindObject {
		return val
	}
	return MergeOrdered(tplVal, val)
}

func ensureObjectChildSchema(objNode *Node, key string, childVal *OrderedValue) {
	if objNode.Properties == nil {
		objNode.Properties = make(map[string]*Node)
	}
	if _, ok := objNode.Properties[key]; !ok {
		objNode.Properties[key] = inferPlain(childVal)
	}
	if !slices.Contains(objNode.Order, key) {
		objNode.Order = append(objNode.Order, key)
	}
}

func deleteObjectChildSchema(objNode *Node, key string) {
	if objNode.Properties != nil {
		delete(objNode.Properties, key)
	}
	objNode.Order = slices.DeleteFunc(objNode.Order, func(k string) bool { return k == key })
}

func hasRawValue(raw json.RawMessage) bool {
	trimmed := bytes.TrimSpace(raw)
	return len(trimmed) > 0 && string(trimmed) != "null"
}

func parsePatchJSON(raw json.RawMessage) (*OrderedValue, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("缺失字段")
	}
	return ParseJSON(trimmed)
}

func toNumber(v *OrderedValue) (float64, bool) {
	if v == nil {
		return 0, false
	}
	switch v.Kind {
	case KindNumber:
		f, err := strconv.ParseFloat(v.Number, 64)
		return f, err == nil && !math.IsNaN(f) && !math.IsInf(f, 0)
	case KindString:
		f, err := strconv.ParseFloat(strings.TrimSpace(v.Str), 64)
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

func segIndex(seg pathSeg) (int, bool) {
	if seg.isIndex {
		return seg.index, true
	}
	idx, err := strconv.Atoi(seg.key)
	return idx, err == nil
}

func parsePath(path string) ([]pathSeg, error) {
	if path == "" {
		return nil, nil
	}
	var segs []pathSeg
	i := 0
	for i < len(path) {
		switch path[i] {
		case '.':
			i++
			if i >= len(path) {
				return nil, fmt.Errorf("无效路径 %q", path)
			}
		case '[':
			end := strings.IndexByte(path[i+1:], ']')
			if end < 0 {
				return nil, fmt.Errorf("路径 %q 缺少 ']'", path)
			}
			inside := strings.TrimSpace(path[i+1 : i+1+end])
			i += end + 2
			if len(inside) >= 2 && ((inside[0] == '"' && inside[len(inside)-1] == '"') || (inside[0] == '\'' && inside[len(inside)-1] == '\'')) {
				segs = append(segs, pathSeg{key: inside[1 : len(inside)-1]})
			} else if idx, err := strconv.Atoi(inside); err == nil {
				segs = append(segs, pathSeg{index: idx, isIndex: true})
			} else {
				segs = append(segs, pathSeg{key: inside})
			}
		default:
			start := i
			for i < len(path) && path[i] != '.' && path[i] != '[' {
				i++
			}
			segs = append(segs, pathSeg{key: path[start:i]})
		}
	}
	return segs, nil
}

func cloneSchema(s Schema) Schema {
	return Schema{Root: cloneNode(s.Root)}
}

func cloneNode(n *Node) *Node {
	if n == nil {
		return nil
	}
	cp := *n
	cp.Required = slices.Clone(n.Required)
	cp.Template = bytes.Clone(n.Template)
	cp.Order = slices.Clone(n.Order)
	cp.Items = cloneNode(n.Items)
	if n.Properties != nil {
		cp.Properties = make(map[string]*Node, len(n.Properties))
		for k, v := range n.Properties {
			cp.Properties[k] = cloneNode(v)
		}
	}
	return &cp
}
