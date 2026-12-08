<?php

namespace FlowCatalyst\Generated\Endpoint;

class DeleteFeatureFlagClientOverride extends \FlowCatalyst\Generated\Runtime\Client\BaseEndpoint implements \FlowCatalyst\Generated\Runtime\Client\Endpoint
{
    protected $appCode;
    protected $key;
    protected $clientId;
    /**
     * @param string $appCode Application code
     * @param string $key Feature flag key
     * @param string $clientId Client ID (clt_...) or client identifier slug
     * @param array{
     *    "X-On-Behalf-Of"?: string, //Person the calling service account acts for, recorded in audit logs and domain events. Honoured only from service accounts.
     * } $headerParameters
     */
    public function __construct(string $appCode, string $key, string $clientId, array $headerParameters = [])
    {
        $this->appCode = $appCode;
        $this->key = $key;
        $this->clientId = $clientId;
        $this->headerParameters = $headerParameters;
    }
    use \FlowCatalyst\Generated\Runtime\Client\EndpointTrait;
    public function getMethod(): string
    {
        return 'DELETE';
    }
    public function getUri(): string
    {
        return str_replace(['{appCode}', '{key}', '{clientId}'], [rawurlencode($this->appCode), rawurlencode($this->key), rawurlencode($this->clientId)], '/api/applications/{appCode}/flags/{key}/clients/{clientId}');
    }
    public function getBody(\Symfony\Component\Serializer\SerializerInterface $serializer, $streamFactory = null): array
    {
        return [[], null];
    }
    public function getExtraHeaders(): array
    {
        return ['Accept' => ['application/json']];
    }
    protected function getHeadersOptionsResolver(): \Symfony\Component\OptionsResolver\OptionsResolver
    {
        $optionsResolver = parent::getHeadersOptionsResolver();
        $optionsResolver->setDefined(['X-On-Behalf-Of']);
        $optionsResolver->setRequired([]);
        $optionsResolver->setDefaults([]);
        $optionsResolver->addAllowedTypes('X-On-Behalf-Of', ['string']);
        return $optionsResolver;
    }
    /**
     * {@inheritdoc}
     *
     *
     * @return null|\FlowCatalyst\Generated\Model\ErrorModel
     */
    protected function transformResponseBody(\Psr\Http\Message\ResponseInterface $response, \Symfony\Component\Serializer\SerializerInterface $serializer, ?string $contentType = null)
    {
        $status = $response->getStatusCode();
        $body = (string) $response->getBody();
        if (204 === $status) {
            return null;
        }
        if (stripos(strtolower($contentType), 'application/json') !== false) {
            return $serializer->deserialize($body, 'FlowCatalyst\Generated\Model\ErrorModel', 'json');
        }
    }
    public function getAuthenticationScopes(): array
    {
        return [];
    }
}