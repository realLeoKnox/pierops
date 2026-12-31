package jsonrpc

import (
	"strconv"

	"github.com/komari-monitor/komari/database/clients"
	"github.com/komari-monitor/komari/database/models"
	"github.com/komari-monitor/komari/database/tasks"
	"github.com/komari-monitor/komari/pkg/rpc"
)

func publicIDs() (map[string]bool, *rpc.JsonRpcError) {
	ids, err := clients.PublicIDs()
	if err != nil {
		return nil, rpc.MakeError(rpc.InternalError, "Public nodes unavailable", nil)
	}
	return ids, nil
}

func requirePublicNode(uuid string) *rpc.JsonRpcError {
	ids, err := publicIDs()
	if err != nil {
		return err
	}
	if !ids[uuid] {
		return rpc.MakeError(rpc.InvalidParams, "Node not found", nil)
	}
	return nil
}

// A public sample belongs to a current task AND a visible assigned source.
// Task names can contain private destinations and have no public alias field.
type publicProbes struct {
	list    []models.PingTask
	byID    map[string]models.PingTask
	sources map[string]map[string]bool
}

func visibleProbes(ids map[string]bool) (publicProbes, *rpc.JsonRpcError) {
	var p publicProbes
	rows, err := tasks.GetAllPingTasks()
	if err != nil {
		return p, rpc.MakeError(rpc.InternalError, "Public tasks unavailable", nil)
	}
	p.byID = make(map[string]models.PingTask)
	p.sources = make(map[string]map[string]bool)
	for _, task := range rows {
		assigned := make(map[string]bool)
		sources := make(models.StringArray, 0, len(task.Clients))
		for _, id := range task.Clients {
			if ids[id] && !assigned[id] {
				assigned[id] = true
				sources = append(sources, id)
			}
		}
		if len(sources) == 0 {
			continue
		}
		key := strconv.FormatUint(uint64(task.Id), 10)
		task.Clients = sources
		task.Name = "Probe #" + key
		task.Target = ""
		p.list = append(p.list, task)
		p.byID[key] = task
		p.sources[key] = assigned
	}
	return p, nil
}

func (p publicProbes) allows(taskID, node string) bool {
	return p.sources[taskID][node]
}

func (p publicProbes) filter(rows []models.PingRecord) []models.PingRecord {
	out := rows[:0]
	for _, row := range rows {
		if p.allows(strconv.FormatUint(uint64(row.TaskId), 10), row.Client) {
			out = append(out, row)
		}
	}
	return out
}
