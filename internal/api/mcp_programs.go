package api

import (
	"github.com/modelcontextprotocol/go-sdk/mcp"

	"felis.lolicon.best/internal/apis/felis/v1alpha1"
)

type programInput struct {
	Program string `json:"program" jsonschema:"name of the program as list_programs gives it"`
}

func (c *agentCall) addProgramTools(s *mcp.Server) {
	addRoute(c, s, "GET /api/v1/programs",
		newTool(toolReads, "list_programs", "List the programs this key reaches, such as frp clients. The server tools for starting, stopping, files, console output and backups take their names too."),
		func(noInput) routeCall { return routeCall{} })

	type createInput struct {
		Name    string                `json:"name" jsonschema:"identifier: lower-case letters, digits and hyphens; servers and programs share their names"`
		Display string                `json:"display_name,omitempty" jsonschema:"name that people see"`
		Kind    string                `json:"kind" jsonschema:"frpc for an frp client, jar for a Java program, image for any container image (staff only)"`
		Image   string                `json:"image,omitempty" jsonschema:"image of an image program with its registry, such as docker.io/library/nginx:1.29"`
		Java    int                   `json:"java,omitempty" jsonschema:"8, 17, 21 or 25, for a jar program"`
		Jar     string                `json:"jar,omitempty" jsonschema:"path of the jar in the program's files; it can be uploaded after the creation"`
		Memory  string                `json:"memory" jsonschema:"such as 512Mi; 128Mi is enough for an frp client"`
		Storage string                `json:"storage" jsonschema:"disk space, at least 1Gi"`
		Reach   v1alpha1.ProgramReach `json:"reach,omitempty" jsonschema:"what it may connect to besides the internet: servers for their additional ports, gameEntry and cidrs by staff only; saving frp tunnels sets this by itself"`
	}
	addRoute(c, s, "POST /api/v1/programs", newTool(toolChanges, "create_program", "Create a program that runs beside the servers. It is created stopped; start_server starts it."),
		func(in createInput) routeCall {
			return routeCall{body: map[string]any{
				"name": in.Name, "displayName": in.Display, "kind": in.Kind, "image": in.Image, "java": in.Java, "jar": in.Jar,
				"memory": in.Memory, "storage": in.Storage, "reach": in.Reach,
			}}
		})

	addRoute(c, s, "GET /api/v1/programs/{name}/frp", newTool(toolReads, "get_frp_tunnels", "Show the frp server and the tunnels of an frp client."),
		func(in programInput) routeCall { return routeCall{path: onServer(in.Program)} })
	type tunnelsInput struct {
		programInput
		ServerAddr string      `json:"server_addr" jsonschema:"host name or IP address of the frp server"`
		ServerPort int         `json:"server_port" jsonschema:"port of the frp server, usually 7000"`
		User       string      `json:"user,omitempty" jsonschema:"user name, if the frp server asks for one"`
		Token      *string     `json:"token,omitempty" jsonschema:"leave out to keep the stored token"`
		Tunnels    []frpTunnel `json:"tunnels" jsonschema:"all tunnels; each leads to the game entry, to a server and port, or to a private address and port"`
		Revision   string      `json:"revision" jsonschema:"revision from get_frp_tunnels"`
	}
	addRoute(c, s, "PUT /api/v1/programs/{name}/frp",
		newTool(toolDestroys, "set_frp_tunnels", "Replace the tunnels of an frp client. A running one uses them after restart_server."),
		func(in tunnelsInput) routeCall {
			return routeCall{path: onServer(in.Program), body: writeFrpRequest{
				ServerAddr: in.ServerAddr, ServerPort: in.ServerPort, User: in.User, Token: in.Token, Tunnels: in.Tunnels, Revision: in.Revision,
			}}
		})
}
