package app

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"text/tabwriter"

	"github.com/spf13/pflag"

	"github.com/baojie/tibi/internal/store"
	"github.com/baojie/tibi/internal/units"
)

// parseQuota reads a size such as 10GiB; "" and "none" mean unlimited.
func parseQuota(v string) (*int64, error) {
	if v == "" || v == "none" {
		return nil, nil
	}
	n, err := units.ParseBytes(v)
	if err != nil || n <= 0 {
		return nil, fmt.Errorf("invalid quota %q (want a size such as 10GiB, or none)", v)
	}
	return &n, nil
}

// tokenUser finds the user a new token is for. Without a name it is the
// only user; with several the name is required, because guessing wrong would
// hand one user's items to another.
func tokenUser(ctx context.Context, st *store.Store, name string) (*store.User, error) {
	if name != "" {
		return st.UserByName(ctx, name)
	}
	us, err := st.ListUsers(ctx)
	if err != nil {
		return nil, err
	}
	if len(us) != 1 {
		return nil, errors.New("there are several users: say whose token this is with --user NAME (see tibi admin user list)")
	}
	return &us[0].User, nil
}

// WarnTokensWithoutUser logs tokens that do not work because they have no
// user: their holders get 401 and nobody can list their items.
func WarnTokensWithoutUser(ctx context.Context, st *store.Store, log *slog.Logger) error {
	names, err := st.TokensWithoutUser(ctx)
	if err != nil {
		return err
	}
	if len(names) > 0 {
		log.Warn("tokens without a user do not work and nobody sees their items; run: tibi admin token assign NAME --user USER", "tokens", names)
	}
	return nil
}

// adminUser implements `tibi admin user`.
func adminUser(sub string, args []string, stdout, stderr io.Writer) error {
	var quota string
	in, fs, err := openForAdmin("admin user "+sub, args, stderr, func(fs *pflag.FlagSet) {
		if sub == "add" {
			fs.StringVar(&quota, "quota", "", "upload quota over all of the user's tokens, e.g. 10GiB (default unlimited)")
		}
	})
	if err != nil {
		return err
	}
	defer in.Close()
	ctx := context.Background()
	want := map[string]int{"add": 1, "list": 0, "quota": 2, "disable": 1, "enable": 1}
	if n, ok := want[sub]; !ok || fs.NArg() != n {
		fmt.Fprint(stderr, adminUsage)
		return fmt.Errorf("unknown or incomplete command: admin user %s", sub)
	}
	name := fs.Arg(0)
	switch sub {
	case "add":
		q, err := parseQuota(quota)
		if err != nil {
			return err
		}
		if _, err := in.Store.CreateUser(ctx, name, q); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "added user %s; next: tibi admin token create --user %q --name NAME --scopes upload,delete,read_private\n", name, name)
	case "quota":
		q, err := parseQuota(fs.Arg(1))
		if err != nil {
			return err
		}
		if err := in.Store.SetUserQuota(ctx, name, q); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "quota of %s: %s\n", name, fmtQuota(q))
	case "disable":
		if err := in.Store.DisableUser(ctx, name); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "disabled %s: its tokens no longer work; its items and their links are kept\n", name)
	case "enable":
		if err := in.Store.EnableUser(ctx, name); err != nil {
			return err
		}
		fmt.Fprintf(stderr, "enabled %s\n", name)
	case "list":
		us, err := in.Store.ListUsers(ctx)
		if err != nil {
			return err
		}
		tw := tabwriter.NewWriter(stdout, 0, 4, 2, ' ', 0)
		fmt.Fprintln(tw, "NAME\tTOKENS\tITEMS\tUSED\tQUOTA\tCREATED\tSTATUS")
		for _, u := range us {
			status := "active"
			if u.DisabledAt != nil {
				status = "disabled " + fmtTime(*u.DisabledAt)
			}
			fmt.Fprintf(tw, "%s\t%d\t%d\t%s\t%s\t%s\t%s\n", u.Name, u.Tokens, u.Items, units.FormatBytes(u.UsedBytes),
				fmtQuota(u.QuotaBytes), fmtTime(u.CreatedAt), status)
		}
		return tw.Flush()
	}
	return nil
}

func fmtQuota(q *int64) string {
	if q == nil {
		return "unlimited"
	}
	return units.FormatBytes(*q)
}
