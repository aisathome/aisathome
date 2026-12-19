// SPDX-License-Identifier: Apache-2.0
package pilot

import (
	"errors"
	"fmt"
	"runtime"
	"unsafe"

	"golang.org/x/sys/windows"
)

// The performance counters (PDH), by their English names: Windows translates them otherwise.
var (
	pdh                  = windows.NewLazySystemDLL("pdh.dll")
	pdhOpenQuery         = pdh.NewProc("PdhOpenQueryW")
	pdhAddEnglishCounter = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollectQueryData  = pdh.NewProc("PdhCollectQueryData")
	pdhGetCounterArray   = pdh.NewProc("PdhGetFormattedCounterArrayW")
	pdhCloseQuery        = pdh.NewProc("PdhCloseQuery")
)

const (
	pdhFmtDouble   = 0x00000200
	pdhFmtNoCap100 = 0x00008000
	pdhMoreData    = 0x800007D2
)

// pdhItem is PDH_FMT_COUNTERVALUE_ITEM_W with a double, on 64-bit Windows (the only one the node is
// built for).
type pdhItem struct {
	name   *uint16 // in the same buffer, after the items
	status uint32
	_      uint32
	value  float64
}

// pdhQuery is an open query with its counters.
type pdhQuery struct {
	h        uintptr
	counters []uintptr
}

// openPDH opens a query for the counter paths (English) and takes the first sample.
func openPDH(paths ...string) (*pdhQuery, error) {
	if err := pdh.Load(); err != nil {
		return nil, err
	}
	q := &pdhQuery{}
	if r, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&q.h))); r != 0 {
		return nil, fmt.Errorf("PdhOpenQuery: 0x%X", uint32(r))
	}
	for _, p := range paths {
		u, err := windows.UTF16PtrFromString(p)
		if err != nil {
			q.close()
			return nil, err
		}
		var c uintptr
		if r, _, _ := pdhAddEnglishCounter.Call(q.h, uintptr(unsafe.Pointer(u)), 0, uintptr(unsafe.Pointer(&c))); r != 0 {
			q.close()
			return nil, fmt.Errorf("no performance counter %s: 0x%X", p, uint32(r))
		}
		q.counters = append(q.counters, c)
	}
	// A counter without instances (no GPU program runs) is no data, not an error: read tells.
	pdhCollectQueryData.Call(q.h)
	return q, nil
}

func (q *pdhQuery) close() { pdhCloseQuery.Call(q.h) }

// collect takes another sample: a rate is the mean between the last two.
func (q *pdhQuery) collect() error {
	if r, _, _ := pdhCollectQueryData.Call(q.h); r != 0 {
		return fmt.Errorf("PdhCollectQueryData: 0x%X", uint32(r))
	}
	return nil
}

// values are counter i's valid values by instance.
func (q *pdhQuery) values(i int) (map[string]float64, error) {
	var items []pdhItem // holds the names too; pdhItem for its alignment
	for try := 0; try < 5; try++ {
		size, n := uint32(len(items))*uint32(unsafe.Sizeof(pdhItem{})), uint32(0)
		var buf uintptr
		if len(items) > 0 {
			buf = uintptr(unsafe.Pointer(&items[0]))
		}
		r, _, _ := pdhGetCounterArray.Call(q.counters[i], pdhFmtDouble|pdhFmtNoCap100,
			uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&n)), buf)
		runtime.KeepAlive(items)
		switch uint32(r) {
		case pdhMoreData: // the first call asks for the size; instances may come between two calls
			items = make([]pdhItem, size/uint32(unsafe.Sizeof(pdhItem{}))+64)
			continue
		case 0:
			out := make(map[string]float64, n)
			for _, it := range items[:min(int(n), len(items))] {
				if it.name != nil && it.status <= 1 { // PDH_CSTATUS_VALID_DATA, PDH_CSTATUS_NEW_DATA
					out[windows.UTF16PtrToString(it.name)] = it.value
				}
			}
			runtime.KeepAlive(items)
			return out, nil
		}
		return nil, fmt.Errorf("PdhGetFormattedCounterArray: 0x%X", uint32(r))
	}
	return nil, errors.New("the counters' instances kept changing")
}

// watchGPU reads Windows' GPU counters (Windows 10 1709 and later) when the returned function is
// called; the load is the mean since this call. enginePID is asked then: the engine may have restarted.
func watchGPU(enginePID func() int) (gpuStop, error) {
	q, err := openPDH(`\GPU Process Memory(*)\Dedicated Usage`, `\GPU Process Memory(*)\Shared Usage`,
		`\GPU Engine(*)\Utilization Percentage`)
	if err != nil {
		return nil, err
	}
	return func() ([]any, error) {
		defer q.close()
		if err := q.collect(); err != nil {
			return nil, err
		}
		var c gpuCounters
		for i, m := range []*map[string]float64{&c.dedicated, &c.shared, &c.busy} {
			v, err := q.values(i)
			if err != nil && i < 2 { // the memory alone is worth logging
				return nil, err
			}
			*m = v
		}
		return c.summary(enginePID())
	}, nil
}
