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
class SyncFlagRequestItemNormalizer implements DenormalizerInterface, NormalizerInterface, DenormalizerAwareInterface, NormalizerAwareInterface
{
    use DenormalizerAwareTrait;
    use NormalizerAwareTrait;
    use CheckArray;
    use ValidatorTrait;
    public function supportsDenormalization(mixed $data, string $type, ?string $format = null, array $context = []): bool
    {
        return $type === \FlowCatalyst\Generated\Model\SyncFlagRequestItem::class;
    }
    public function supportsNormalization(mixed $data, ?string $format = null, array $context = []): bool
    {
        return is_object($data) && get_class($data) === \FlowCatalyst\Generated\Model\SyncFlagRequestItem::class;
    }
    public function denormalize(mixed $data, string $type, ?string $format = null, array $context = []): mixed
    {
        $object = new \FlowCatalyst\Generated\Model\SyncFlagRequestItem();
        if (null === $data || false === \is_array($data)) {
            return $object;
        }
        if (isset($data['$ref']) && !isset($data['type']) && !isset($data['properties']) && !isset($data['allOf'])) {
            return new Reference($data['$ref'], $context['document-origin']);
        }
        if (isset($data['$recursiveRef'])) {
            return new Reference($data['$recursiveRef'], $context['document-origin']);
        }
        if (\array_key_exists('exposeToClient', $data) && \is_int($data['exposeToClient'])) {
            $data['exposeToClient'] = (bool) $data['exposeToClient'];
        }
        if (\array_key_exists('allowedValues', $data) && $data['allowedValues'] !== null) {
            $values = [];
            foreach ($data['allowedValues'] as $value) {
                $values[] = $value;
            }
            $object->setAllowedValues($values);
        }
        elseif (\array_key_exists('allowedValues', $data) && $data['allowedValues'] === null) {
            $object->setAllowedValues(null);
        }
        if (\array_key_exists('defaultValue', $data) && $data['defaultValue'] !== null) {
            $object->setDefaultValue($data['defaultValue']);
        }
        elseif (\array_key_exists('defaultValue', $data) && $data['defaultValue'] === null) {
            $object->setDefaultValue(null);
        }
        if (\array_key_exists('description', $data) && $data['description'] !== null) {
            $object->setDescription($data['description']);
        }
        elseif (\array_key_exists('description', $data) && $data['description'] === null) {
            $object->setDescription(null);
        }
        if (\array_key_exists('exposeToClient', $data) && $data['exposeToClient'] !== null) {
            $object->setExposeToClient($data['exposeToClient']);
        }
        elseif (\array_key_exists('exposeToClient', $data) && $data['exposeToClient'] === null) {
            $object->setExposeToClient(null);
        }
        if (\array_key_exists('governance', $data) && $data['governance'] !== null) {
            $object->setGovernance($data['governance']);
        }
        elseif (\array_key_exists('governance', $data) && $data['governance'] === null) {
            $object->setGovernance(null);
        }
        if (\array_key_exists('key', $data) && $data['key'] !== null) {
            $object->setKey($data['key']);
        }
        elseif (\array_key_exists('key', $data) && $data['key'] === null) {
            $object->setKey(null);
        }
        if (\array_key_exists('lifecycle', $data) && $data['lifecycle'] !== null) {
            $object->setLifecycle($data['lifecycle']);
        }
        elseif (\array_key_exists('lifecycle', $data) && $data['lifecycle'] === null) {
            $object->setLifecycle(null);
        }
        if (\array_key_exists('reviewAfter', $data) && $data['reviewAfter'] !== null) {
            $object->setReviewAfter($data['reviewAfter']);
        }
        elseif (\array_key_exists('reviewAfter', $data) && $data['reviewAfter'] === null) {
            $object->setReviewAfter(null);
        }
        if (\array_key_exists('valueType', $data) && $data['valueType'] !== null) {
            $object->setValueType($data['valueType']);
        }
        elseif (\array_key_exists('valueType', $data) && $data['valueType'] === null) {
            $object->setValueType(null);
        }
        return $object;
    }
    public function normalize(mixed $data, ?string $format = null, array $context = []): array|string|int|float|bool|\ArrayObject|null
    {
        $dataArray = [];
        if ($data->isInitialized('allowedValues') && null !== $data->getAllowedValues()) {
            $values = [];
            foreach ($data->getAllowedValues() as $value) {
                $values[] = $value;
            }
            $dataArray['allowedValues'] = $values;
        }
        $dataArray['defaultValue'] = $data->getDefaultValue();
        if ($data->isInitialized('description') && null !== $data->getDescription()) {
            $dataArray['description'] = $data->getDescription();
        }
        if ($data->isInitialized('exposeToClient') && null !== $data->getExposeToClient()) {
            $dataArray['exposeToClient'] = $data->getExposeToClient();
        }
        if ($data->isInitialized('governance') && null !== $data->getGovernance()) {
            $dataArray['governance'] = $data->getGovernance();
        }
        $dataArray['key'] = $data->getKey();
        if ($data->isInitialized('lifecycle') && null !== $data->getLifecycle()) {
            $dataArray['lifecycle'] = $data->getLifecycle();
        }
        if ($data->isInitialized('reviewAfter') && null !== $data->getReviewAfter()) {
            $dataArray['reviewAfter'] = $data->getReviewAfter();
        }
        $dataArray['valueType'] = $data->getValueType();
        return $dataArray;
    }
    public function getSupportedTypes(?string $format = null): array
    {
        return [\FlowCatalyst\Generated\Model\SyncFlagRequestItem::class => false];
    }
}