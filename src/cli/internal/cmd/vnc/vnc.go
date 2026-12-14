/*
Copyright 2018 The KubeVirt Authors
Copyright 2024 Flant JSC

Licensed under the Apache License, Version 2.0 (the "License");
you may not use this file except in compliance with the License.
You may obtain a copy of the License at

    http://www.apache.org/licenses/LICENSE-2.0

Unless required by applicable law or agreed to in writing, software
distributed under the License is distributed on an "AS IS" BASIS,
WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
See the License for the specific language governing permissions and
limitations under the License.

Initially copied from https://github.com/kubevirt/kubevirt/blob/main/pkg/virtctl/vnc/vnc.go
*/

package vnc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/spf13/cobra"
	"k8s.io/klog/v2"

	virtualizationv1alpha2 "github.com/deckhouse/virtualization/api/client/generated/clientset/versioned/typed/core/v1alpha2"
	"github.com/deckhouse/virtualization/api/client/kubeclient"
	subv1alpha2 "github.com/deckhouse/virtualization/api/subresources/v1alpha2"
	"github.com/deckhouse/virtualization/src/cli/internal/clientconfig"
	"github.com/deckhouse/virtualization/src/cli/internal/session"
	"github.com/deckhouse/virtualization/src/cli/internal/templates"
	"github.com/deckhouse/virtualization/src/cli/internal/util"
)

const (
	ListenTimeout = 60 * time.Second

	// TigerVNC for macOS
	// https://github.com/TigerVNC/tigervnc/releases
	macOSTigerVNC              = "TigerVNC.app/Contents/MacOS/vncviewer"
	macOSTigerVNCLegacyPattern = `TigerVNC [Vv]iewer*.app/Contents/MacOS/TigerVNC [Vv]iewer`

	// Chicken for macOS
	// https://sourceforge.net/projects/chicken/
	macOSChickenVNC = "Chicken.app/Contents/MacOS/Chicken"

	// RealVNC Viewer for macOS
	// https://www.realvnc.com/en/connect/download/viewer/macos/
	macOSRealVNCLegacy = "VNC Viewer.app/Contents/MacOS/vncviewer"
	macOSRealVNC       = "RealVNC Connect Viewer.app/Contents/MacOS/rvncconnect"

	RemoteViewer = "remote-viewer"
	TigerVNC     = "vncviewer"
)

var listenAddressFmt string

var (
	listenAddress = "127.0.0.1"
	proxyOnly     bool
	customPort    = 0
	// Defaults chosen by measurement, see tigerVncArgs. Level 6 is also what
	// the web console asks for, so both consoles look the same.
	qualityLevel  = 6
	compressLevel = 6
	// set when the user passed --quality or --compress explicitly
	viewerPrefsSet bool
)

var (
	clientAndNamespaceFromContext = clientconfig.ClientAndNamespaceFromContext
	connectFunc                   = connect
)

func NewCommand() *cobra.Command {
	vnc := &VNC{}
	cmd := &cobra.Command{
		Use:     "vnc VirtualMachine",
		Short:   "Open a vnc connection to a virtual machine.",
		Example: usage(),
		Args:    templates.ExactArgs("vnc", 1),
		RunE:    vnc.Run,
	}
	cmd.Flags().StringVar(&listenAddress, "address", listenAddress, "--address=127.0.0.1: Setting this will change the listening address of the VNC server. Example: --address=0.0.0.0 will make the server listen on all interfaces.")
	cmd.Flags().BoolVar(&proxyOnly, "proxy-only", proxyOnly, "--proxy-only=false: Setting this true will run only the vnc proxy and show the port where VNC viewers can connect")
	cmd.Flags().IntVar(&customPort, "port", customPort,
		"--port=0: Assigning a port value to this will try to run the proxy on the given port if the port is accessible; If unassigned, the proxy will run on a random port")
	cmd.Flags().BoolVar(&vnc.force, "force", false, "Connect without asking, even when somebody else is using the VNC.")
	cmd.Flags().IntVar(&qualityLevel, "quality", qualityLevel,
		"--quality=6: Image quality from 0 to 9. Up to 7 the server encodes smooth areas as JPEG, 8 and 9 stay lossless at the cost of bandwidth")
	cmd.Flags().IntVar(&compressLevel, "compress", compressLevel,
		"--compress=6: Compression effort from 0 to 9. Higher spends more CPU on both ends; above 6 the gain is negligible")
	cmd.SetUsageTemplate(templates.UsageTemplate())

	return cmd
}

type VNC struct {
	force bool
}

func (o *VNC) Run(cmd *cobra.Command, args []string) error {
	targetNamespace, vmName, err := templates.ParseTarget(args[0])
	if err != nil {
		return err
	}

	for name, value := range map[string]int{"quality": qualityLevel, "compress": compressLevel} {
		if value < 0 || value > 9 {
			return fmt.Errorf("--%s must be between 0 and 9, got %d", name, value)
		}
	}

	viewerPrefsSet = cmd.Flags().Changed("quality") || cmd.Flags().Changed("compress")

	// Connecting takes the VNC over, so ask about it first — once, before the loop below.
	client, defaultNamespace, _, err := clientAndNamespaceFromContext(cmd.Context())
	if err != nil {
		return err
	}

	askNamespace := targetNamespace
	if askNamespace == "" {
		askNamespace = defaultNamespace
	}

	if session.AskBeforeConnecting(cmd.Context(), client.VirtualMachines(askNamespace), vmName,
		subv1alpha2.VNCSession, o.force) == session.Abort {
		return nil
	}

	// Format the listening address to account for the port (ex: 127.0.0.0:5900)
	// Set listenAddress to localhost if proxy-only flag is not set
	if !proxyOnly {
		listenAddress = "127.0.0.1"
		klog.V(2).Infof("--proxy-only is set to false, listening on %s\n", listenAddress)
	}

	listenAddressFmt = listenAddress + ":%d"

	lnAddr, err := net.ResolveTCPAddr("tcp", fmt.Sprintf(listenAddressFmt, customPort))
	if err != nil {
		return fmt.Errorf("can't resolve the address: %s", err.Error())
	}

	// The local tcp server is used to proxy the podExec websock connection to vnc client
	ln, err := net.ListenTCP("tcp", lnAddr)
	if err != nil {
		return fmt.Errorf("can't listen on unix socket: %s", err.Error())
	}
	// End of pre-flight checks. Everything looks good, we can start
	// the goroutines and let the data flow
	for {
		select {
		case <-cmd.Context().Done():
			return nil
		default:
			client, defaultNamespace, _, err := clientAndNamespaceFromContext(cmd.Context())
			if err != nil {
				return err
			}

			namespace := targetNamespace
			if namespace == "" {
				namespace = defaultNamespace
			}

			cmd.Printf("Connecting to %s VNC...\n", vmName)

			err = connectFunc(cmd.Context(), ln, client, cmd, namespace, vmName)
			if err != nil {
				// The user stopped the command: exit without the retry delay.
				if cmd.Context().Err() != nil {
					return nil
				}

				if strings.Contains(err.Error(), "not found") {
					return err
				}

				var e *websocket.CloseError
				if errors.As(err, &e) {
					switch e.Code {
					case websocket.CloseGoingAway:
						cmd.Printf(util.CloseGoingAwayMessage)
						return nil
					case websocket.CloseAbnormalClosure:
						cmd.Printf(util.CloseAbnormalClosureMessage)
					}
				} else {
					cmd.Printf("%s\n", err)
				}

				select {
				case <-cmd.Context().Done():
					return nil
				case <-time.After(time.Second):
				}
			} else {
				return err
			}
		}
	}
}

func connect(ctx context.Context, ln *net.TCPListener, virtCli kubeclient.Client, cmd *cobra.Command, namespace, vmName string) (err error) {
	// setup connection with VM
	vnc, _, err := virtCli.VirtualMachines(namespace).VNC(ctx, vmName, nil)
	if err != nil {
		return fmt.Errorf("can't access VM %s: %s", vmName, err.Error())
	}

	//                                       -> pipeInWriter  -> pipeInReader
	// remote-viewer -> unix sock connection
	//                                       <- pipeOutReader <- pipeOutWriter
	pipeInReader, pipeInWriter := io.Pipe()
	pipeOutReader, pipeOutWriter := io.Pipe()

	doneChan := make(chan struct{}, 1)

	listenResErr := make(chan error)
	writeStopErr := make(chan error)
	readStopErr := make(chan error)
	viewResErr := make(chan error)
	k8ResErr := make(chan error)

	port := ln.Addr().(*net.TCPAddr).Port
	ctx, cancelCtx := context.WithCancel(ctx)

	go func() {
		// transfer data from/to the VM
		err := vnc.Stream(virtualizationv1alpha2.StreamOptions{
			In:  pipeInReader,
			Out: pipeOutWriter,
		})
		if err != nil {
			k8ResErr <- err
		}
	}()

	go func() {
		start := time.Now()

		klog.V(2).Infof("trying to connect to the VM with timeout: %v", ListenTimeout)
		// Don't set deadline if only proxy is running and VNC is to be connected manually
		if !proxyOnly {
			// exit early if spawning vnc client fails
			err := ln.SetDeadline(time.Now().Add(ListenTimeout))
			if err != nil {
				listenResErr <- err
			}
		}

		fd, err := ln.Accept()
		if err != nil {
			klog.V(2).Infof("Failed to accept unix sock connection. %s", err.Error())

			listenResErr <- err
		}
		defer fd.Close()

		klog.V(2).Infof("VNC Client connected in %v", time.Since(start))
		templates.PrintWarningForPausedVM(ctx, virtCli, vmName, namespace)

		// write to FD <- pipeOutReader
		go func() {
			_, err := io.Copy(fd, pipeOutReader)
			if err != nil {
				readStopErr <- err
			}
		}()

		// read from FD -> pipeInWriter
		go func() {
			_, err := io.Copy(pipeInWriter, fd)
			if err != nil {
				writeStopErr <- err
			}
		}()

		// don't terminate until vnc client is done
		<-doneChan
	}()

	go func() {
		if proxyOnly {
			optionString, err := json.Marshal(struct {
				Port int `json:"port"`
			}{port})
			if err != nil {
				viewResErr <- fmt.Errorf("error encountered: %s", err.Error())
				return
			}

			_, err = fmt.Fprintln(cmd.OutOrStdout(), string(optionString))
			if err != nil {
				viewResErr <- fmt.Errorf("error encountered: %s", err.Error())
				return
			}
			// Keep the proxy alive until the context is canceled so VNC clients
			// can connect to the listener. Closing doneChan here would tear
			// down the listener immediately after printing the port.
			<-ctx.Done()
			close(doneChan)
		} else {
			// execute VNC Viewer
			checkAndRunVNCViewer(ctx, doneChan, viewResErr, port)
		}
	}()

	select {
	case <-ctx.Done():
	case <-doneChan:
	case err = <-k8ResErr:
	case err = <-viewResErr:
	case err = <-listenResErr:
	}

	cancelCtx()

	return err
}

func checkAndRunVNCViewer(ctx context.Context, doneChan chan struct{}, viewResErr chan error, port int) {
	defer close(doneChan)

	var (
		err    error
		output []byte
		args   []string
		vncBin string
	)

	osType := runtime.GOOS
	switch osType {
	case "darwin":
		vncBin, args, err = findMacOSVNCViewer("/Applications", port)
		if err != nil {
			viewResErr <- err
			return
		}
	case "linux", "windows":
		// remote-viewer is preferred, but it cannot be told about quality or
		// compression: gtk-vnc does not send those pseudo-encodings at all. So
		// when the user asked for specific values, hand over to TigerVNC, which
		// does, and fall back to remote-viewer only if it is missing.
		if _, err := exec.LookPath(RemoteViewer); err == nil && !viewerPrefsSet {
			vncBin = RemoteViewer
			args = remoteViewerArgs(port)
		} else if _, err := exec.LookPath(TigerVNC); err == nil {
			vncBin = TigerVNC
			args = tigerVncArgs(port)
		} else {
			viewResErr <- fmt.Errorf("could not find %s or %s binary in $PATH",
				RemoteViewer, TigerVNC)

			return
		}
	default:
		viewResErr <- fmt.Errorf("virtctl does not support VNC on %v", osType)
		return
	}

	if vncBin == "" {
		klog.Errorf("No supported VNC app found in %s", osType)

		viewResErr <- fmt.Errorf("no supported VNC app found in %s", osType)
	} else {
		klog.V(4).Infof("Executing commandline: '%s %v'", vncBin, args)
		// #nosec No risk for attacket injection. vncBin and args include predefined strings
		cmd := exec.CommandContext(ctx, vncBin, args...)

		output, err = cmd.CombinedOutput()
		if err != nil {
			klog.V(2).Infof("%s execution failed: %v, output: %v", vncBin, err, string(output))

			viewResErr <- err
		} else {
			klog.V(2).Infof("%v output: %v", vncBin, string(output))
		}
	}
}

func findMacOSVNCViewer(applicationsDir string, port int) (string, []string, error) {
	tigerVNC := filepath.Join(applicationsDir, macOSTigerVNC)
	if executable, err := isExecutableFile(tigerVNC); err != nil {
		return "", nil, err
	} else if executable {
		return tigerVNC, tigerVncArgs(port), nil
	}

	matches, err := filepath.Glob(filepath.Join(applicationsDir, macOSTigerVNCLegacyPattern))
	if err != nil {
		return "", nil, err
	}

	for index := len(matches) - 1; index >= 0; index-- {
		path := matches[index]
		if executable, err := isExecutableFile(path); err != nil {
			return "", nil, err
		} else if executable {
			return path, tigerVncArgs(port), nil
		}
	}

	chickenVNC := filepath.Join(applicationsDir, macOSChickenVNC)
	if executable, err := isExecutableFile(chickenVNC); err != nil {
		return "", nil, err
	} else if executable {
		return chickenVNC, chickenVncArgs(port), nil
	}

	classicRealVNC := filepath.Join(applicationsDir, macOSRealVNCLegacy)
	if executable, err := isExecutableFile(classicRealVNC); err != nil {
		return "", nil, err
	} else if executable {
		return classicRealVNC, realVncArgs(port), nil
	}

	_, remoteViewerErr := exec.LookPath(RemoteViewer)
	if remoteViewerErr == nil {
		return RemoteViewer, remoteViewerArgs(port), nil
	}

	realVNC := filepath.Join(applicationsDir, macOSRealVNC)
	if executable, err := isExecutableFile(realVNC); err != nil {
		return "", nil, err
	} else if executable {
		return realVNC, realVncArgs(port), nil
	}

	return "", nil, remoteViewerErr
}

func isExecutableFile(path string) (bool, error) {
	info, err := os.Stat(path)
	if errors.Is(err, os.ErrNotExist) || errors.Is(err, syscall.ENOTDIR) {
		return false, nil
	}

	if err != nil {
		return false, err
	}

	mode := info.Mode()

	return mode.IsRegular() && mode.Perm()&0o111 != 0, nil
}

func tigerVncArgs(port int) (args []string) {
	args = append(args, fmt.Sprintf(listenAddressFmt, port))
	// Ask for the same Tight setup the web console uses, so both consoles look
	// and feel alike. AutoSelect would override these, and FullColor matters
	// because at 8 bits per pixel the server never picks JPEG at all. Measured
	// on a 1280x800 Windows desktop: 64 KiB per frame at 141 fps against
	// 719 KiB at 38 fps with the client defaults.
	args = append(args,
		"-AutoSelect=0",
		"-PreferredEncoding=Tight",
		fmt.Sprintf("-QualityLevel=%d", qualityLevel),
		fmt.Sprintf("-CompressLevel=%d", compressLevel),
		"-FullColor",
	)
	if klog.V(4).Enabled() {
		args = append(args, "Log=*:stderr:100")
	}

	return args
}

func chickenVncArgs(port int) (args []string) {
	args = append(args, fmt.Sprintf(listenAddressFmt, port))
	return args
}

func realVncArgs(port int) (args []string) {
	args = append(args, fmt.Sprintf(listenAddressFmt, port))
	args = append(args, "-WarnUnencrypted=0")
	args = append(args, "-Shared=0")

	args = append(args, "-ShareFiles=0")
	if klog.V(4).Enabled() {
		args = append(args, "-log=*:stderr:100")
	}

	return args
}

func remoteViewerArgs(port int) (args []string) {
	args = append(args, fmt.Sprintf("vnc://127.0.0.1:%d", port))
	if klog.V(4).Enabled() {
		args = append(args, "--debug")
	}

	return args
}

func usage() string {
	return `  # Connect to 'testvm' via remote-viewer:
   {{ProgramName}} vnc myvm
   {{ProgramName}} vnc myvm.mynamespace
   {{ProgramName}} vnc myvm -n mynamespace
   # Connect without asking, even when somebody else is using the VNC:
   {{ProgramName}} vnc --force myvm`
}
