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
		newTool(toolReads, "list_programs", "List the programs that run beside the servers: any container image with any command. The server tools for starting, stopping, files, console output and backups take their names too."),
		func(noInput) routeCall { return routeCall{} })

	type createInput struct {
		Name          string                  `json:"name" jsonschema:"identifier: lower-case letters, digits and hyphens; servers and programs share their names, and servers reach the program under it"`
		Display       string                  `json:"display_name,omitempty" jsonschema:"name that people see"`
		Image         string                  `json:"image" jsonschema:"any Linux image, such as nginx:1.29 or docker.io/library/eclipse-temurin:21-jre"`
		CommandLine   string                  `json:"command_line,omitempty" jsonschema:"runs through /bin/sh in /data, where the program's files are; leave out to run the image's own command"`
		Args          []string                `json:"args,omitempty" jsonschema:"arguments for the image's own command; only without command_line"`
		Env           []v1alpha1.EnvVar       `json:"env,omitempty" jsonschema:"environment variables"`
		RunAs         string                  `json:"run_as,omitempty" jsonschema:"uid or uid:gid; root by default"`
		Mounts        []v1alpha1.ProgramMount `json:"mounts,omitempty" jsonschema:"files or folders below /data (source) that also appear at another path of the container (path)"`
		OpenToServers bool                    `json:"open_to_servers,omitempty" jsonschema:"lets game servers connect to the program"`
		Ports         []v1alpha1.ExtraPort    `json:"ports,omitempty" jsonschema:"ports to open on the host; the platform picks the outside number"`
		Memory        string                  `json:"memory" jsonschema:"such as 512Mi"`
		Storage       string                  `json:"storage" jsonschema:"disk space for /data, at least 1Gi"`
	}
	addRoute(c, s, "POST /api/v1/programs",
		newTool(toolChanges, "create_program", "Create a program from an image and a command. It is created stopped, so files can be uploaded first; start_server starts it. Only what it writes below /data or a mount is kept over a restart."),
		func(in createInput) routeCall {
			return routeCall{body: createProgramRequest{
				Name: in.Name, DisplayName: in.Display, Image: in.Image, CommandLine: in.CommandLine, Args: in.Args, Env: in.Env, RunAs: in.RunAs,
				Mounts: in.Mounts, OpenToServers: in.OpenToServers, ExtraPorts: in.Ports, Memory: in.Memory, Storage: in.Storage,
			}}
		})

	type updateInput struct {
		programInput
		Image         *string                  `json:"image,omitempty" jsonschema:"another image; the same tag again fetches its newest version"`
		CommandLine   *string                  `json:"command_line,omitempty" jsonschema:"empty to run the image's own command"`
		Args          *[]string                `json:"args,omitempty"`
		RunAs         *string                  `json:"run_as,omitempty" jsonschema:"empty for root"`
		Mounts        *[]v1alpha1.ProgramMount `json:"mounts,omitempty" jsonschema:"all mounts; the ones left out are removed"`
		OpenToServers *bool                    `json:"open_to_servers,omitempty"`
	}
	addRoute(c, s, "PATCH /api/v1/programs/{name}",
		newTool(toolDestroys, "update_program", "Change what a program runs. Fields left out stay as they are; a running program uses the change after restart_server."),
		func(in updateInput) routeCall {
			return routeCall{path: onServer(in.Program), body: patchProgramRequest{
				Image: in.Image, CommandLine: in.CommandLine, Args: in.Args, RunAs: in.RunAs, Mounts: in.Mounts, OpenToServers: in.OpenToServers,
			}}
		})

	addRoute(c, s, "GET /api/v1/programs/{name}/frp", newTool(toolReads, "get_frp_tunnels", "Show the frp server and the tunnels in the frpc.toml of a program."),
		func(in programInput) routeCall { return routeCall{path: onServer(in.Program)} })
	type tunnelsInput struct {
		programInput
		ServerAddr string      `json:"server_addr" jsonschema:"host name or IP address of the frp server"`
		ServerPort int         `json:"server_port" jsonschema:"port of the frp server, usually 7000"`
		User       string      `json:"user,omitempty" jsonschema:"user name, if the frp server asks for one"`
		Token      *string     `json:"token,omitempty" jsonschema:"leave out to keep the stored token"`
		Tunnels    []frpTunnel `json:"tunnels" jsonschema:"all tunnels; each leads to the game entry, or to a port of a host: a server or program by its name, or any address"`
		Revision   string      `json:"revision" jsonschema:"revision from get_frp_tunnels"`
	}
	addRoute(c, s, "PUT /api/v1/programs/{name}/frp",
		newTool(toolDestroys, "set_frp_tunnels", "Replace the tunnels in the frpc.toml of a program. A running frp client uses them after restart_server."),
		func(in tunnelsInput) routeCall {
			return routeCall{path: onServer(in.Program), body: writeFrpRequest{
				ServerAddr: in.ServerAddr, ServerPort: in.ServerPort, User: in.User, Token: in.Token, Tunnels: in.Tunnels, Revision: in.Revision,
			}}
		})
}
