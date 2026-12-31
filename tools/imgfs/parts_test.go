// SPDX-License-Identifier: BSD-3-Clause

package main

import (
	"math"
	"slices"
	"strings"
	"testing"
)

func TestParse(t *testing.T) {
	const size = 64 << 20
	for _, c := range []struct {
		list, device string
		want         []partition
	}{
		{"mmcblk0:4M(boot),-(root)", "", []partition{{1, "boot", 0, 4 << 20}, {2, "root", 4 << 20, 60 << 20}}},
		{"blkdevparts=a:1k(x)ro,0x200@010000(y)lk,2K;", "",
			[]partition{{1, "x", 0, 1024}, {2, "y", 4096, 512}, {3, "", 4608, 2048}}},
		{"a:1(x);b:1G@1m(past)rolk", "b", []partition{{1, "past", 1 << 20, 1 << 30}}},
		{"a:-@1M()", "a", []partition{{1, "", 1 << 20, 63 << 20}}},
		{"a:7E(x)", "", []partition{{1, "x", 0, 7 << 60}}},
	} {
		got, err := parse(c.list, c.device, size)
		if err != nil || !slices.Equal(got, c.want) {
			t.Errorf("%s is %v, %v, want %v", c.list, got, err, c.want)
		}
	}
	for list, device := range map[string]string{
		"": "", "a": "", ":1": "", "a:": "", "a:(x)": "", "a:0(x)": "", "a:1@(x)": "", "a:1(x": "", "a:1(x)rw": "", "a:-1": "",
		"a:+1": "", "a:0b1": "", "a:0x(x)": "", "a:8E(x)": "", "a:9223372036854775808": "", "a:7E,7E": "", "a:64M,-": "",
		"a:1;b:1": "", "a:1": "b", "a:1,,1": "", "a:1" + strings.Repeat(",1", maxPartitions): "",
	} {
		if got, err := parse(list, device, size); err == nil {
			t.Errorf("%.40q is %v", list, got)
		}
	}
}

func FuzzParse(f *testing.F) {
	for _, s := range []string{"mmcblk0:4M(boot),-(root)", "a:1k(x)ro,0x200@010(y)lk;b:7E@7E", "a:-@1"} {
		f.Add(s, "", int64(1<<20))
	}
	f.Fuzz(func(t *testing.T, list, device string, size int64) {
		all, err := parse(list, device, max(0, size))
		if err == nil && len(all) == 0 {
			t.Error("there is no partition, and no error")
		}
		for _, p := range all {
			if p.At < 0 || p.Size <= 0 || p.Size > math.MaxInt64-p.At {
				t.Errorf("a partition is %v", p)
			}
		}
	})
}
