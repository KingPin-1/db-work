package config

import (
	"encoding/json"
	"os"
	"testing"

	"github.com/KingPin-1/db-work/internal/jsv"
	"github.com/KingPin-1/db-work/internal/werr"
)

type vectorFile struct {
	Env []struct {
		Text    string     `json:"text"`
		Ok      [][]string `json:"ok"`
		Error   string     `json:"error"`
		Message string     `json:"message"`
	} `json:"env"`
	Config []struct {
		Text    string `json:"text"`
		Ok      bool   `json:"ok"`
		Error   string `json:"error"`
		Message string `json:"message"`
	} `json:"config"`
	Ports []struct {
		Home     string `json:"home"`
		Instance string `json:"instance"`
		Port     int    `json:"port"`
	} `json:"ports"`
}

func loadVectors(t *testing.T) vectorFile {
	data, err := os.ReadFile("testdata/vectors.json")
	if err != nil {
		t.Fatal(err)
	}
	var v vectorFile
	json.Unmarshal(data, &v)
	return v
}

func TestEnvVectors(t *testing.T) {
	for _, v := range loadVectors(t).Env {
		got, err := ParseEnv(v.Text)
		if v.Error != "" {
			we, ok := err.(*werr.Error)
			if !ok || we.Code != v.Error || we.Message != v.Message {
				t.Errorf("%q: %v, want %s", v.Text, err, v.Message)
			}
			continue
		}
		if err != nil {
			t.Errorf("%q: %v", v.Text, err)
			continue
		}
		if len(got.Keys) != len(v.Ok) {
			t.Errorf("%q: %v, want %v", v.Text, got.Vals, v.Ok)
			continue
		}
		for i, kv := range v.Ok {
			if got.Keys[i] != kv[0] || got.Vals[kv[0]] != kv[1] {
				t.Errorf("%q: %v, want %v", v.Text, got.Vals, v.Ok)
			}
		}
	}
}

func TestConfigVectors(t *testing.T) {
	for _, v := range loadVectors(t).Config {
		tree, err := jsv.Parse(v.Text)
		if err != nil {
			t.Fatal(err)
		}
		_, err = Validate(jsv.Reorder(tree))
		if v.Ok {
			if err != nil {
				t.Errorf("%s: %v", v.Text, err)
			}
			continue
		}
		we, ok := err.(*werr.Error)
		if !ok || we.Code != v.Error || we.Message != v.Message {
			t.Errorf("%s: %v, want %s %s", v.Text, err, v.Error, v.Message)
		}
	}
}

func TestPortVectors(t *testing.T) {
	t.Setenv("DB_WORK_PORT", "")
	for _, v := range loadVectors(t).Ports {
		if Instance(v.Home) != v.Instance || Port(v.Home) != v.Port {
			t.Errorf("%s: %s %d, want %s %d", v.Home, Instance(v.Home), Port(v.Home), v.Instance, v.Port)
		}
	}
	t.Setenv("DB_WORK_PORT", "18555")
	if Port("/x") != 18555 {
		t.Error("DB_WORK_PORT")
	}
}

func TestSecretPrecedence(t *testing.T) {
	env := &Env{File: map[string]string{"A": "file", "B": "file"}, Process: func(k string) (string, bool) {
		if k == "A" {
			return "process", true
		}
		return "", false
	}}
	if v, _ := env.Secret("A"); v != "process" {
		t.Fatal("process env should win over .env")
	}
	env.HasCaller, env.Caller = true, map[string]string{"B": ""}
	if v, _ := env.Secret("A"); v != "file" {
		t.Fatal("a sent caller environment replaces the process environment")
	}
	if _, err := env.Secret("B"); err == nil {
		t.Fatal("an empty caller value must win and fail")
	}
}
