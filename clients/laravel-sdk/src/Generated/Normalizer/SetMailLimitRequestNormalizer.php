<?php

namespace FlowCatalyst\Generated\Normalizer;

use Jane\Component\JsonSchemaRuntime\Reference;
use FlowCatalyst\Generated\Runtime\Normalizer\CheckArray;
use FlowCatalyst\Generated\Runtime\Normalizer\ValidatorTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\DenormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\DenormalizerInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareInterface;
use Symfony\Component\Serializer\Normalizer\NormalizerAwareTrait;
use Symfony\Component\Serializer\Normalizer\NormalizerInterface;
class SetMailLimitRequestNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\SetMailLimitRequest::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\SetMailLimitRequest::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\SetMailLimitRequest();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('$schema', $data) && $data['$schema'] !== null) {
            $object->setDollarSchema($data['$schema']);
            unset($data['$schema']);
        }
        elseif (\array_key_exists('$schema', $data) && $data['$schema'] === null) {
            $object->setDollarSchema(null);
            unset($data['$schema']);
        }
        if (\array_key_exists('action', $data) && $data['action'] !== null) {
            $object->setAction($data['action']);
            unset($data['action']);
        }
        elseif (\array_key_exists('action', $data) && $data['action'] === null) {
            $object->setAction(null);
            unset($data['action']);
        }
        if (\array_key_exists('applicationCode', $data) && $data['applicationCode'] !== null) {
            $object->setApplicationCode($data['applicationCode']);
            unset($data['applicationCode']);
        }
        elseif (\array_key_exists('applicationCode', $data) && $data['applicationCode'] === null) {
            $object->setApplicationCode(null);
            unset($data['applicationCode']);
        }
        if (\array_key_exists('clientId', $data) && $data['clientId'] !== null) {
            $object->setClientId($data['clientId']);
            unset($data['clientId']);
        }
        elseif (\array_key_exists('clientId', $data) && $data['clientId'] === null) {
            $object->setClientId(null);
            unset($data['clientId']);
        }
        if (\array_key_exists('level', $data) && $data['level'] !== null) {
            $object->setLevel($data['level']);
            unset($data['level']);
        }
        elseif (\array_key_exists('level', $data) && $data['level'] === null) {
            $object->setLevel(null);
            unset($data['level']);
        }
        if (\array_key_exists('perDay', $data) && $data['perDay'] !== null) {
            $object->setPerDay($data['perDay']);
            unset($data['perDay']);
        }
        elseif (\array_key_exists('perDay', $data) && $data['perDay'] === null) {
            $object->setPerDay(null);
            unset($data['perDay']);
        }
        if (\array_key_exists('perHour', $data) && $data['perHour'] !== null) {
            $object->setPerHour($data['perHour']);
            unset($data['perHour']);
        }
        elseif (\array_key_exists('perHour', $data) && $data['perHour'] === null) {
            $object->setPerHour(null);
            unset($data['perHour']);
        }
        if (\array_key_exists('perMonth', $data) && $data['perMonth'] !== null) {
            $object->setPerMonth($data['perMonth']);
            unset($data['perMonth']);
        }
        elseif (\array_key_exists('perMonth', $data) && $data['perMonth'] === null) {
            $object->setPerMonth(null);
            unset($data['perMonth']);
        }
        if (\array_key_exists('subdomain', $data) && $data['subdomain'] !== null) {
            $object->setSubdomain($data['subdomain']);
            unset($data['subdomain']);
        }
        elseif (\array_key_exists('subdomain', $data) && $data['subdomain'] === null) {
            $object->setSubdomain(null);
            unset($data['subdomain']);
        }
        if (\array_key_exists('typeCode', $data) && $data['typeCode'] !== null) {
            $object->setTypeCode($data['typeCode']);
            unset($data['typeCode']);
        }
        elseif (\array_key_exists('typeCode', $data) && $data['typeCode'] === null) {
            $object->setTypeCode(null);
            unset($data['typeCode']);
        }
        foreach ($data as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $object[$key] = $value;
            }
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('action') && null !== $data->getAction()) {
            $dataArray['action'] = $data->getAction();
        }
        if ($data->isInitialized('applicationCode') && null !== $data->getApplicationCode()) {
            $dataArray['applicationCode'] = $data->getApplicationCode();
        }
        if ($data->isInitialized('clientId') && null !== $data->getClientId()) {
            $dataArray['clientId'] = $data->getClientId();
        }
        $dataArray['level'] = $data->getLevel();
        if ($data->isInitialized('perDay') && null !== $data->getPerDay()) {
            $dataArray['perDay'] = $data->getPerDay();
        }
        if ($data->isInitialized('perHour') && null !== $data->getPerHour()) {
            $dataArray['perHour'] = $data->getPerHour();
        }
        if ($data->isInitialized('perMonth') && null !== $data->getPerMonth()) {
            $dataArray['perMonth'] = $data->getPerMonth();
        }
        if ($data->isInitialized('subdomain') && null !== $data->getSubdomain()) {
            $dataArray['subdomain'] = $data->getSubdomain();
        }
        if ($data->isInitialized('typeCode') && null !== $data->getTypeCode()) {
            $dataArray['typeCode'] = $data->getTypeCode();
        }
        foreach ($data->additionalPropertyEntries() as $key => $value) {
            if (preg_match('/.*/', (string) $key)) {
                $dataArray[$key] = $value;
            }
        }
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\SetMailLimitRequest::class => false];
    }
}