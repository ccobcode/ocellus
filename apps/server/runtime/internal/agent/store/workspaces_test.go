package store

import (
	"context"
	"slices"
	"testing"

	"github.com/ccobcode/ocellus/runtime/internal/editor/workspace"
)

// 工作空间自己的配置: 目录, 环境变量与执行环境的覆盖各存各的, 互不覆盖; 各项都回到跟随时那一行删掉.
func TestWorkspaceConfigSavesDoNotOverwriteEachOther(t *testing.T) {
	st, ctx := testStore(t), context.Background()
	env, mode := "A=1", "docker"
	if err := st.SaveWorkspaceDirs(ctx, 7, "/src/app", "/src/lib"); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWorkspaceEnv(ctx, 7, &env); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWorkspaceEnvironment(ctx, 7, workspace.EnvironmentOverride{Mode: &mode}); err != nil {
		t.Fatal(err)
	}
	c, ok, err := st.WorkspaceConfig(ctx, 7)
	if err != nil || !ok || !slices.Equal(c.Dirs, []string{"/src/app", "/src/lib"}) || c.Env == nil || *c.Env != env ||
		c.Environment.Mode == nil || *c.Environment.Mode != mode || c.Environment.Image != nil {
		t.Fatalf("config: %+v %v %v", c, ok, err)
	}
	if err := st.SaveWorkspaceEnv(ctx, 8, &env); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWorkspaceEnv(ctx, 8, nil); err != nil {
		t.Fatal(err)
	}
	if _, ok, err := st.WorkspaceConfig(ctx, 8); err != nil || ok {
		t.Fatalf("back to following everything drops the row: %v %v", ok, err)
	}
	if err := st.SaveWorkspaceEnvironment(ctx, 7, workspace.EnvironmentOverride{}); err != nil {
		t.Fatal(err)
	}
	if err := st.SaveWorkspaceEnv(ctx, 7, nil); err != nil {
		t.Fatal(err)
	}
	all, err := st.WorkspaceConfigs(ctx)
	if err != nil || len(all) != 1 || len(all[7].Dirs) != 2 || all[7].Env != nil || all[7].Environment != (workspace.EnvironmentOverride{}) {
		t.Fatalf("the directory stays: %+v %v", all, err)
	}
	if err := st.DeleteWorkspaceConfig(ctx, 7); err != nil {
		t.Fatal(err)
	}
	if all, err := st.WorkspaceConfigs(ctx); err != nil || len(all) != 0 {
		t.Fatalf("deleted: %+v %v", all, err)
	}
}
