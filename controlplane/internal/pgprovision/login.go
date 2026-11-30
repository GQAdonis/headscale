package pgprovision

import (
	"context"

	"github.com/jackc/pgx/v5"
)

// DisableLogin sets role name to NOLOGIN when it carries ownerUID's stamp
// (threat model L6): while a deleted Tenant waits out its grace period,
// its database credential, still stored in the tenant namespace, can no
// longer open a session. Sessions already open are left alone; the purge
// terminates them.
//
// It is idempotent and touches nothing else: an absent role, or one
// stamped for another Tenant or not at all, is left as it is and disabled
// is false. disabled is true when the stamped role is now NOLOGIN. It
// takes no provisioning lock: ALTER ROLE ... NOLOGIN is a single statement
// and Ensure never runs for a Tenant that is being deleted.
func (p *Provisioner) DisableLogin(ctx context.Context, name, ownerUID string) (disabled bool, err error) {
	if err := ValidateIdentifier(name); err != nil {
		return false, err
	}

	if err := ValidateOwnerUID(ownerUID); err != nil {
		return false, err
	}

	scrub := func(op string, err error) error {
		return scrubbed(op, err, string(p.admin.Password))
	}

	cfg, err := p.admin.adminConnConfig(p.admin.DBName)
	if err != nil {
		return false, scrub("build admin connection", err)
	}

	c, err := p.dial(ctx, cfg)
	if err != nil {
		return false, scrub("connect to postgres "+p.admin.Address()+" as admin", err)
	}

	defer func() {
		closeCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), closeTimeout)
		defer cancel()

		_ = c.Close(closeCtx) // the connection is discarded either way
	}()

	role, err := lookupRole(ctx, c, name)
	if err != nil {
		return false, scrub("disable login of role "+name, err)
	}

	if !role.exists || role.comment != OwnerComment(ownerUID) {
		return false, nil
	}

	if _, err := c.Exec(ctx, "ALTER ROLE "+pgx.Identifier{name}.Sanitize()+" NOLOGIN"); err != nil {
		return false, scrub("disable login of role "+name, err)
	}

	return true, nil
}
