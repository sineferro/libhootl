// SPDX-License-Identifier: BSD-3-Clause

package service

import (
	"encoding/json"
	"maps"
	"net/http"
	"slices"
	"strconv"
	"strings"
)

const (
	sessionServicePath = rootPath + "/SessionService"
	accountServicePath = rootPath + "/AccountService"
	accountsPath       = accountServicePath + "/Accounts"
	rolesPath          = accountServicePath + "/Roles"
)

const readable = "GET, HEAD"

type object = map[string]any

// privileges are those that DMTF gives to the three roles.
var privileges = map[Role][]string{
	Administrator: {"Login", "ConfigureManager", "ConfigureUsers", "ConfigureSelf", "ConfigureComponents"},
	Operator:      {"Login", "ConfigureSelf", "ConfigureComponents"},
	ReadOnly:      {"Login", "ConfigureSelf"},
}

func link(path string) object { return object{"@odata.id": path} }

func resource(path, typ, id, name string, more object) object {
	more["@odata.id"], more["@odata.type"], more["Id"], more["Name"] = path, typ, id, name
	return more
}

func collection(path, typ, name string, ids []string) object {
	members := []any{}
	for _, id := range ids {
		members = append(members, link(path+"/"+id))
	}
	return object{"@odata.id": path, "@odata.type": "#" + typ + "." + typ, "Name": name,
		"Members": members, "Members@odata.count": len(members)}
}

func sessionResource(id, name string) object {
	return resource(sessionsPath+"/"+id, "#Session.v1_7_0.Session", id, "Session "+id,
		object{"UserName": name, "Password": nil, "SessionType": "Redfish"})
}

// own returns the resource at a path and the methods it takes: one of the service's, or one of the program's.
func (q *request) own(path string) (v any, allow string, ok bool) {
	switch {
	case path == rootPath:
		v, err := q.root()
		if err != nil {
			q.log.Error("the program's service root is no object", "error", err)
			q.broken = true
		}
		return v, readable, err == nil
	case path == odataPath:
		v, ok := q.odata()
		return v, readable, ok
	case path == sessionServicePath || strings.HasPrefix(path, sessionServicePath+"/"):
		return q.sessionService(path)
	case path == accountServicePath || strings.HasPrefix(path, accountServicePath+"/"):
		v, ok := q.accountService(path)
		return v, readable, ok
	case !strings.HasPrefix(path, rootPath+"/"):
		return nil, "", false
	}
	v, patchable, ok := q.state().Resource(path)
	allow = readable
	if patchable && q.config.Patch != nil {
		allow += ", " + http.MethodPatch
	}
	return v, allow, ok
}

// root is the service root: what the program says of it, and what the service adds.
func (q *request) root() (map[string]any, error) {
	out := object{}
	if v, _, ok := q.state().Resource(rootPath); ok {
		b, err := json.Marshal(v)
		if err != nil {
			return nil, err
		}
		if err := json.Unmarshal(b, &out); err != nil {
			return nil, err
		}
	}
	for name, usual := range map[string]string{"Id": "RootService", "Name": "Root Service"} {
		if out[name] == nil {
			out[name] = usual
		}
	}
	links, _ := out["Links"].(object)
	if links == nil {
		links = object{}
	}
	links["Sessions"] = link(sessionsPath)
	maps.Copy(out, object{
		"@odata.id": rootPath + "/", "@odata.type": "#ServiceRoot.v1_17_0.ServiceRoot", "RedfishVersion": "1.20.0",
		"SessionService": link(sessionServicePath), "AccountService": link(accountServicePath), "Links": links,
		"ProtocolFeaturesSupported": object{
			"ExpandQuery": object{
				"ExpandAll": true, "Levels": true, "Links": true, "NoLinks": true, "MaxLevels": MaxExpandLevels,
			},
			"SelectQuery": true, "FilterQuery": false, "OnlyMemberQuery": false, "TopSkipQuery": false, "ExcerptQuery": false,
		},
	})
	return out, nil
}

// odata is the service document of OData: the resources that the root links to.
func (q *request) odata() (any, bool) {
	root, err := q.root()
	if err != nil {
		return nil, false
	}
	entry := func(name string, url any) object { return object{"name": name, "kind": "Singleton", "url": url} }
	value := []any{entry("Service", rootPath+"/")}
	for _, name := range slices.Sorted(maps.Keys(root)) {
		// A link of the program's came through JSON, as the service's own are too.
		if m, ok := root[name].(object); ok && len(m) == 1 && m["@odata.id"] != nil {
			value = append(value, entry(name, m["@odata.id"]))
		}
	}
	return object{"@odata.context": metadataPath, "value": value}, true
}

func (q *request) sessionService(path string) (any, string, bool) {
	switch path {
	case sessionServicePath:
		return resource(path, "#SessionService.v1_1_9.SessionService", "SessionService", "Session Service", object{
			"ServiceEnabled": true, "SessionTimeout": int(SessionTimeout.Seconds()), "Sessions": link(sessionsPath),
		}), readable, true
	case sessionsPath:
		ids := q.table.list(q.users)
		return collection(path, "SessionCollection", "Sessions", ids), readable + ", " + http.MethodPost, true
	}
	id, below := strings.CutPrefix(path, sessionsPath+"/")
	name, ok := q.table.owner(id, q.users)
	if !below || !ok {
		return nil, "", false
	}
	return sessionResource(id, name), readable + ", " + http.MethodDelete, true
}

func (q *request) accountService(path string) (any, bool) {
	accounts := q.users
	roles := []Role{Administrator, Operator, ReadOnly}
	switch path {
	case accountServicePath:
		return resource(path, "#AccountService.v1_12_0.AccountService", "AccountService", "Account Service",
			object{"ServiceEnabled": true, "Accounts": link(accountsPath), "Roles": link(rolesPath)}), true
	case accountsPath:
		var ids []string
		for i := range accounts {
			ids = append(ids, strconv.Itoa(i+1))
		}
		return collection(path, "ManagerAccountCollection", "Accounts", ids), true
	case rolesPath:
		var ids []string
		for _, r := range roles {
			ids = append(ids, string(r))
		}
		return collection(path, "RoleCollection", "Roles", ids), true
	}
	if id, ok := strings.CutPrefix(path, rolesPath+"/"); ok {
		if !slices.Contains(roles, Role(id)) {
			return nil, false
		}
		return resource(path, "#Role.v1_3_0.Role", id, id,
			object{"RoleId": id, "IsPredefined": true, "AssignedPrivileges": privileges[Role(id)]}), true
	}
	id, ok := strings.CutPrefix(path, accountsPath+"/")
	i, err := strconv.Atoi(id)
	if !ok || err != nil || i < 1 || i > len(accounts) || id != strconv.Itoa(i) {
		return nil, false
	}
	a := accounts[i-1]
	return resource(path, "#ManagerAccount.v1_8_0.ManagerAccount", id, "Account "+id, object{
		"UserName": a.Name, "Password": nil, "RoleId": a.Role, "Enabled": true, "Locked": false,
		"AccountTypes": []string{"Redfish"}, "Links": object{"Role": link(rolesPath + "/" + string(a.Role))},
	}), true
}
