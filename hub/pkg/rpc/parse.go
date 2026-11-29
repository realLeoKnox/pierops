package rpc

import (
	"bytes"
	"encoding/json"
	"io"
)

const MaxBatchRequests = 32

// ParseRequest 解析单个 JSON-RPC 请求。返回请求与错误（解析层面）。
func ParseRequest(data []byte) (*JsonRpcRequest, *JsonRpcError) {
	requests, err := ParseRequests(data)
	if err != nil {
		return nil, err
	}
	if len(requests) == 0 {
		return nil, &JsonRpcError{Code: InvalidRequest, Message: "no requests found"}
	}
	return requests[0], nil
}

// ParseRequests 解析单个或批量 JSON-RPC 请求。返回请求切片与错误（解析层面），
// 若是批量空数组则返回 InvalidRequest 错误（协议要求）。
func ParseRequests(data []byte) ([]*JsonRpcRequest, *JsonRpcError) {
	data = bytes.TrimSpace(data)
	if len(data) == 0 {
		return nil, &JsonRpcError{Code: ParseError, Message: "empty body"}
	}
	first := data[0]
	if first == '{' { // 单个
		var r JsonRpcRequest
		if err := json.Unmarshal(data, &r); err != nil {
			return nil, &JsonRpcError{Code: ParseError, Message: "invalid json", Data: err.Error()}
		}
		if e := r.Validate(); e != nil {
			return nil, e
		}
		return []*JsonRpcRequest{&r}, nil
	}
	if first == '[' {
		decoder := json.NewDecoder(bytes.NewReader(data))
		if _, err := decoder.Token(); err != nil {
			return nil, &JsonRpcError{Code: ParseError, Message: "invalid json"}
		}
		res := make([]*JsonRpcRequest, 0, MaxBatchRequests)
		for decoder.More() {
			if len(res) == MaxBatchRequests {
				return nil, &JsonRpcError{Code: InvalidRequest, Message: "batch request limit exceeded"}
			}
			var req JsonRpcRequest
			if err := decoder.Decode(&req); err != nil {
				return nil, &JsonRpcError{Code: ParseError, Message: "invalid json"}
			}
			if err := req.Validate(); err != nil {
				return nil, err
			}
			res = append(res, &req)
		}
		if _, err := decoder.Token(); err != nil {
			return nil, &JsonRpcError{Code: ParseError, Message: "invalid json"}
		}
		var extra any
		if decoder.Decode(&extra) != io.EOF {
			return nil, &JsonRpcError{Code: ParseError, Message: "single JSON value required"}
		}
		if len(res) == 0 {
			return nil, &JsonRpcError{Code: InvalidRequest, Message: "empty batch"}
		}
		return res, nil
	}

	return nil, &JsonRpcError{Code: ParseError, Message: "invalid json: not object/array"}
}
