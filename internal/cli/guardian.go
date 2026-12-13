package cli

import (
	"fmt"
	"os"
	"strconv"
	"time"

	"github.com/spf13/cobra"

	"github.com/inferal-oss/ainspect/internal/arm"
	"github.com/inferal-oss/ainspect/internal/guardian"
	"github.com/inferal-oss/ainspect/internal/monitor"
)

func guardianCmd() *cobra.Command {
	var (
		interval time.Duration
		watch    bool
		keep     bool
		takeOver bool
	)
	cmd := &cobra.Command{
		Use:   "guardian",
		Short: "Keep runaway agent tool runs from freezing the machine (headless)",
		Long: `Watches memory pressure and CPU saturation and, before the machine freezes,
steps in on the agent tool runs responsible:

  elevated  free memory low or falling fast — notify only
  high      ~2 minutes from exhaustion — deprioritize the fastest-growing run
  critical  ~30 seconds from exhaustion — pause the fastest-growing run
  CPU       machine saturated by agents — deprioritize the heaviest run

Only processes spawned by chats are touched; agents themselves, desktop apps
and ainspect's own terminal are never. Every step is logged (see "guardian
log") and can be undone with "guardian restore" or from "ainspect top" (l).
After memory has been ok for a minute, paused runs are resumed and
priorities restored, except a run paused a second time. When this command
stops, it restores what it did (--keep-on-exit to leave it).

If ARM's host guardian (getarm.org) is running and acting, ainspect leaves
the processes it acts on, and pressure notifications, to it.

Deprioritizing uses macOS's background policy, which throttles CPU and I/O
and is fully reversible. On Linux it renices to 19, which only root can undo.`,
		RunE: func(cmd *cobra.Command, _ []string) error {
			log := guardian.OpenLog(guardian.DefaultLogPath())
			g := guardian.New(guardian.DefaultPolicy(), guardian.System{}, log)
			peer := arm.NewPeer()
			g.Peer = peer
			printEvent(g.SetAct(!watch))
			if takeOver && !watch {
				if st, _ := peer.Status(); st.Acting() {
					if err := peer.TakeOver(); err != nil {
						return fmt.Errorf("taking over from ARM's guardian: %w", err)
					}
					fmt.Println("ARM's guardian holds its steps while this runs; it acts again when this stops.")
					defer peer.HandBack()
				}
			}
			fmt.Fprintln(os.Stderr, "logging to", log.Path())
			s := monitor.NewSampler()
			t := time.NewTicker(interval)
			defer t.Stop()
			for {
				snap, err := s.Sample(cmd.Context())
				if err != nil {
					return err
				}
				if snap.Interval > 0 {
					for _, e := range g.Observe(snap) {
						printEvent(e)
					}
				}
				select {
				case <-cmd.Context().Done():
					// Like ARM, undo what we did when we stop: nobody is
					// watching over it any more.
					if !keep {
						for _, e := range g.RestoreAll("guardian stopped") {
							printEvent(e)
						}
					}
					return nil
				case <-t.C:
				}
			}
		},
	}
	cmd.Flags().DurationVarP(&interval, "interval", "i", time.Second, "sampling interval")
	cmd.Flags().BoolVarP(&watch, "watch", "w", false, "assess and log only; never act or notify")
	cmd.Flags().BoolVar(&keep, "keep-on-exit", false, "leave paused and deprioritized runs as they are when stopping")
	cmd.Flags().BoolVar(&takeOver, "take-over-arm", false, "have ARM's host guardian hold its steps while this runs")
	cmd.AddCommand(guardianLogCmd(), guardianRestoreCmd())
	return cmd
}

func guardianLogCmd() *cobra.Command {
	var n int
	cmd := &cobra.Command{
		Use:   "log",
		Short: "Show the guardian's event log and active interventions",
		RunE: func(cmd *cobra.Command, _ []string) error {
			log := guardian.OpenLog(guardian.DefaultLogPath())
			events, active, err := log.Replay(n)
			if err != nil {
				return err
			}
			for _, e := range events {
				printEvent(e)
			}
			if len(events) == 0 {
				fmt.Println("no guardian events yet in", log.Path())
			}
			if len(active) > 0 {
				fmt.Printf("\n%d active interventions:\n", len(active))
				for _, iv := range active {
					fmt.Printf("  %-12s %-14s pid %-7d %s  (%s, since %s)\n", iv.Action, iv.ID, iv.Target.PID,
						truncate(iv.Cmd, 60), iv.ChatTitle, iv.Since.Local().Format(time.DateTime))
				}
				fmt.Println(`undo with "ainspect guardian restore <id|pid>" or --all`)
			}
			return nil
		},
	}
	cmd.Flags().IntVarP(&n, "lines", "n", 50, "number of events to show (0 for all)")
	return cmd
}

func guardianRestoreCmd() *cobra.Command {
	var all bool
	cmd := &cobra.Command{
		Use:   "restore [id | pid]...",
		Short: "Undo guardian interventions (resume / restore priority)",
		RunE: func(cmd *cobra.Command, args []string) error {
			if !all && len(args) == 0 {
				return fmt.Errorf("name interventions by id or pid, or pass --all")
			}
			log := guardian.OpenLog(guardian.DefaultLogPath())
			g := guardian.New(guardian.DefaultPolicy(), guardian.System{}, log)
			restored := 0
			for _, iv := range g.Interventions() {
				if !all && !matchesIntervention(iv, args) {
					continue
				}
				e, err := g.Restore(iv.ID)
				printEvent(e)
				if err != nil {
					fmt.Fprintln(os.Stderr, "  error:", err)
				}
				restored++
			}
			if restored == 0 {
				return fmt.Errorf("no matching active interventions")
			}
			return nil
		},
	}
	cmd.Flags().BoolVarP(&all, "all", "a", false, "restore every active intervention")
	return cmd
}

func matchesIntervention(iv *guardian.Intervention, args []string) bool {
	for _, a := range args {
		if a == iv.ID {
			return true
		}
		if pid, err := strconv.Atoi(a); err == nil {
			for _, r := range iv.Procs {
				if r.PID == pid {
					return true
				}
			}
		}
	}
	return false
}

func printEvent(e guardian.Event) {
	line := fmt.Sprintf("%s  %-12s %s", e.Time.Local().Format("Jan 02 15:04:05"), e.Kind, e.Message)
	if e.Err != "" {
		line += "  error: " + e.Err
	}
	fmt.Println(line)
}
