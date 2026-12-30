package consumer

import (
	"errors"
	"net/url"
	"sync"

	"github.com/free5gc/nef/internal/logger"
	"github.com/free5gc/openapi/bsf/Mgmt"
	"github.com/free5gc/openapi/models"
	"github.com/free5gc/openapi/nrf/NFDisc"
	sbi_metrics "github.com/free5gc/util/metrics/sbi"
)

type nbsfService struct {
	consumer *Consumer

	mu      sync.Mutex
	clients map[string]*Mgmt.APIClient
}

func (s *nbsfService) getManagementClient(uri string) *Mgmt.APIClient {
	s.mu.Lock()
	defer s.mu.Unlock()
	if client, ok := s.clients[uri]; ok {
		return client
	}

	configuration := Mgmt.NewConfiguration()
	configuration.SetBasePath(uri)
	configuration.SetMetrics(sbi_metrics.SbiMetricHook)
	client := Mgmt.NewAPIClient(configuration)
	s.clients[uri] = client
	return client
}

// getServingPcfId asks the BSF which PCF serves the PDU session with the UE address in req (3GPP TS
// 29.521 clause 4.2.4.2). It returns the NF instance ID of the PCF, or "" if no BSF answers or it has no
// binding. After an error of the BSF, the request of the AF must be rejected (3GPP TS 29.522 clause 4.4.7.2).
func (s *nbsfService) getServingPcfId(req *models.Pcf_PolAuth_AppSessionContextReqData) (string, error) {
	query := &Mgmt.GetPCFBindingsRequest{Snssai: req.SliceInfo}
	switch {
	case req.UeIpv4 != "":
		query.SetIpv4Addr(req.UeIpv4)
	case req.UeIpv6 != "":
		query.SetIpv6Prefix(req.UeIpv6 + "/128")
	default:
		return "", nil
	}
	if req.Dnn != "" {
		query.SetDnn(req.Dnn)
	}

	_, uri, err := s.consumer.SearchNFInstances(
		s.consumer.Config().NrfUri(),
		models.Nrf_NFMgmt_ServiceName_NBSF_MANAGEMENT,
		models.Nrf_NFMgmt_NFType_BSF,
		models.Nrf_NFMgmt_NFType_NEF,
		&NFDisc.SearchNFInstancesRequest{
			ServiceNames: []models.Nrf_NFMgmt_ServiceName{models.Nrf_NFMgmt_ServiceName_NBSF_MANAGEMENT},
		},
	)
	if err != nil {
		logger.ConsumerLog.Infof("No BSF to ask for the PCF of a UE address: %v", err)
		return "", nil
	}
	ctx, _, err := s.consumer.Context().GetTokenCtx(
		models.Nrf_NFMgmt_ServiceName_NBSF_MANAGEMENT, models.Nrf_NFMgmt_NFType_BSF)
	if err != nil {
		return "", err
	}
	rsp, err := s.getManagementClient(uri).PCFBindingsCollectionApi.GetPCFBindings(ctx, query)
	var noAnswer *url.Error
	switch {
	case errors.As(err, &noAnswer):
		logger.ConsumerLog.Warnf("No answer from the BSF: %v", err)
		return "", nil
	case err != nil:
		return "", err
	case rsp == nil || rsp.Bsf_Mgmt_PcfBinding == nil: // 204 No Content
		logger.ConsumerLog.Warnf("The BSF has no PCF binding for UE address [%s%s]", req.UeIpv4, req.UeIpv6)
		return "", nil
	}
	return rsp.Bsf_Mgmt_PcfBinding.PcfId, nil
}
