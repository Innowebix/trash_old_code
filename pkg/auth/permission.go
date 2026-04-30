package auth

import "context"

type permissionKey struct{}

func SetPermissions(ctx context.Context, permissions []string) context.Context {
	return context.WithValue(ctx, permissionKey{}, permissions)
}

func HasPermission(ctx context.Context, resource, action string) bool {
	perms, ok := ctx.Value(permissionKey{}).([]string)
	if !ok || len(perms) == 0 {
		return true // backward compat – no permission set = full access
	}
	need := resource + ":" + action
	for _, p := range perms {
		if p == need {
			return true
		}
	}
	return false
}
